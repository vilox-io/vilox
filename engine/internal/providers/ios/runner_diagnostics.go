package ios

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// The native runner can live for hours. Keep its last diagnostic bytes, not an
// ever-growing stdout file.
const runnerTailBytes = 64 << 10

type runnerOutput struct {
	Tail       []byte `json:"tail"`
	TotalBytes int64  `json:"totalBytes"`
	Truncated  bool   `json:"truncated"`
}
type runnerTail struct {
	mu    sync.Mutex
	data  []byte
	total int64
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
	return &runnerTail{}
}
func (b *runnerTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	b.data = appendRunnerTail(b.data, p, runnerTailBytes)
	return n, nil
}
func (b *runnerTail) snapshot() runnerOutput {
	b.mu.Lock()
	defer b.mu.Unlock()
	return runnerOutput{Tail: append([]byte{}, b.data...), TotalBytes: b.total, Truncated: b.total > int64(len(b.data))}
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
	// The result bundle is established by this launch and owned by it: the
	// xcodebuild observer removes it once the host process has exited and the
	// bundle is closed. Vilox never reads the bundle; keeping it would let it
	// grow for the whole runner lifetime. A crashed Engine leaves it behind,
	// but the next successful preparation for the same device removes every
	// earlier directory recorded for it, including directories left by a
	// previous Engine process, so growth stays bounded by one runner lifetime.
	resultBundle := filepath.Join(providers.PreparationDir(p.Registry, r), "result.xcresult")
	removeResultBundle := func() {
		if err := os.RemoveAll(resultBundle); err != nil {
			slog.Warn("remove runner result bundle", "path", resultBundle, "error", err)
		}
	}
	out, diagnostic := newRunnerTail(), newRunnerTail()
	save := func(waitErr error, started bool) error {
		if started {
			removeResultBundle()
		}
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
		logRunnerTerminal(receipt, r)
		return writeRunnerReceipt(filepath.Join(dir, "terminal.json"), receipt)
	}
	if err := p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.xcodeTool, args, out, diagnostic, func(err error) error { return save(err, true) }); err != nil {
		return errors.Join(err, save(err, false))
	}
	return nil
}

func logRunnerTerminal(receipt runnerTerminal, r contracts.PreparationRecord) {
	attributes := []any{"deviceId", r.DeviceID, "preparationId", r.PreparationID, "state", receipt.State, "at", receipt.At}
	if receipt.ExitCode != nil {
		attributes = append(attributes, "exitCode", *receipt.ExitCode)
	}
	if receipt.Signal != "" {
		attributes = append(attributes, "signal", receipt.Signal)
	}
	slog.Warn("iOS Runner terminal state", attributes...)
}
