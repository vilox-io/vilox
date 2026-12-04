package ios

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// The native runner can live for hours. Keep its last diagnostic bytes, not an
// ever-growing stdout file. Hash and byte count describe the full drained stream.
const runnerTailBytes = 64 << 10
const runnerReceiptLimit = 256 << 10
const runnerSummaryLimit = 64 << 10

type runnerOutput struct {
	Tail       []byte `json:"tail"`
	TotalBytes int64  `json:"totalBytes"`
	SHA256     string `json:"sha256"`
	Truncated  bool   `json:"truncated"`
}
type runnerTail struct {
	mu     sync.Mutex
	data   []byte
	total  int64
	digest hash.Hash
}

func appendRunnerTail(tail, p []byte, limit int) []byte {
	if len(p) >= limit {
		return append(tail[:0], p[len(p)-limit:]...)
	}
	if excess := len(tail) + len(p) - limit; excess > 0 {
		copy(tail, tail[excess:])
		tail = tail[:len(tail)-excess]
	}
	return append(tail, p...)
}

func newRunnerTail() *runnerTail {
	return &runnerTail{digest: sha256.New()}
}
func (b *runnerTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	_, _ = b.digest.Write(p)
	b.data = appendRunnerTail(b.data, p, runnerTailBytes)
	return n, nil
}
func (b *runnerTail) snapshot() runnerOutput {
	b.mu.Lock()
	defer b.mu.Unlock()
	return runnerOutput{Tail: append([]byte{}, b.data...), TotalBytes: b.total, SHA256: hex.EncodeToString(b.digest.Sum(nil)), Truncated: b.total > int64(len(b.data))}
}

type runnerTerminal struct {
	Version  string       `json:"version"`
	State    string       `json:"state"`
	At       string       `json:"at"`
	ExitCode *int         `json:"exitCode,omitempty"`
	Signal   string       `json:"signal,omitempty"`
	Error    string       `json:"error,omitempty"`
	Stdout   runnerOutput `json:"stdout"`
	Stderr   runnerOutput `json:"stderr"`
}

func diagnosticPath(p *Provider, r contracts.PreparationRecord, name string) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "runner-diagnostics", name)
}
func writeRunnerReceipt(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
func (p *Provider) startRunner(r contracts.PreparationRecord, args []string) error {
	dir := filepath.Dir(diagnosticPath(p, r, "terminal.json"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	out, diagnostic := newRunnerTail(), newRunnerTail()
	save := func(waitErr error, started bool) error {
		receipt := runnerTerminal{Version: "2", State: "exited", At: time.Now().UTC().Format(time.RFC3339Nano), Stdout: out.snapshot(), Stderr: diagnostic.snapshot()}
		if !started {
			receipt.State = "not_started"
		}
		if waitErr == nil {
			code := 0
			receipt.ExitCode = &code
		} else {
			receipt.Error = waitErr.Error()
			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				code := exit.ExitCode()
				receipt.ExitCode = &code
				if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					receipt.Signal = status.Signal().String()
				}
			}
		}
		return writeRunnerReceipt(filepath.Join(dir, "terminal.json"), receipt)
	}
	if err := p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.xcodeTool, args, out, diagnostic, func(err error) error { return save(err, true) }); err != nil {
		return errors.Join(err, save(err, false))
	}
	return nil
}
