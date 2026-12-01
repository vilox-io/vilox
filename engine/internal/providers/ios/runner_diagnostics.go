package ios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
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
func readRunnerReceipt(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, runnerReceiptLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > runnerReceiptLimit {
		return errors.New("IOS_RUNNER_DIAGNOSTIC_RECEIPT_TOO_LARGE")
	}
	return contracts.DecodeJSON(raw, value)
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

type runnerSummary struct {
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	Body           []byte `json:"body,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	Stdout         []byte `json:"stdout,omitempty"`
	Stderr         []byte `json:"stderr,omitempty"`
	OutputComplete bool   `json:"outputComplete"`
	ExitCode       *int   `json:"exitCode,omitempty"`
}

type runnerDiagnostic struct {
	Version  string          `json:"version"`
	Terminal *runnerTerminal `json:"terminal,omitempty"`
	Gap      string          `json:"gap,omitempty"`
	Summary  runnerSummary   `json:"xcresultSummary"`
}

func (p *Provider) runnerSummary(ctx context.Context, r contracts.PreparationRecord) (runnerSummary, error) {
	path := filepath.Join(providers.PreparationDir(p.Registry, r), "result.xcresult")
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_MISSING"}, nil
	}
	if err != nil {
		return runnerSummary{}, err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"xcresulttool", "get", "test-results", "summary", "--path", path}, OutputLimit: runnerSummaryLimit})
	if ctx.Err() != nil {
		return runnerSummary{}, ctx.Err()
	}
	if err != nil {
		result := runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_SUMMARY_FAILED"}
		var failure *providers.CommandError
		if errors.As(err, &failure) {
			result.Stdout = failure.Stdout
			result.Stderr = failure.Stderr
			result.OutputComplete = failure.OutputComplete
			code := failure.ExitCode
			result.ExitCode = &code
		}
		return result, nil
	}
	if !json.Valid(raw) {
		return runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_SUMMARY_INVALID", Stdout: raw, OutputComplete: true}, nil
	}
	digest := sha256.Sum256(raw)
	code := 0
	return runnerSummary{State: "available", Body: raw, SHA256: hex.EncodeToString(digest[:]), OutputComplete: true, ExitCode: &code}, nil
}

func (p *Provider) InspectPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	var result providers.PreparationDiagnostics
	if resource.Kind != "private_material" || resource.ResourceID != r.PreparationID+":private_material" || resource.OwnerID != r.PreparationID || resource.OwnerScope != "studio" || resource.DeviceID != r.DeviceID {
		return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	diagnostic := runnerDiagnostic{Version: "2"}
	var terminal runnerTerminal
	err := readRunnerReceipt(diagnosticPath(p, r, "terminal.json"), &terminal)
	if errors.Is(err, os.ErrNotExist) {
		// Failed startup can precede launcher creation. Preserve the actual gap.
		diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_TERMINAL_MISSING"
	} else {
		if err != nil {
			diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_TERMINAL_UNAVAILABLE"
		} else if terminal.Version != "2" || (terminal.State != "exited" && terminal.State != "not_started") {
			diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_TERMINAL_INVALID"
		} else {
			valid := true
			for _, output := range []runnerOutput{terminal.Stdout, terminal.Stderr} {
				valid = valid && output.TotalBytes >= int64(len(output.Tail)) && len(output.Tail) <= runnerTailBytes && output.Truncated == (output.TotalBytes > int64(len(output.Tail))) && len(output.SHA256) == 64
			}
			if !valid {
				diagnostic.Gap = "IOS_RUNNER_DIAGNOSTIC_OUTPUT_INVALID"
			} else {
				diagnostic.Terminal = &terminal
			}
		}
	}
	diagnostic.Summary, err = p.runnerSummary(ctx, r)
	if err != nil {
		diagnostic.Summary = runnerSummary{State: "unavailable", Reason: "IOS_XCRESULT_SUMMARY_UNAVAILABLE"}
	}
	raw, err := json.Marshal(diagnostic)
	if err != nil {
		return result, err
	}
	result.ProducerClosed = true
	result.Items = []providers.PreparationDiagnostic{{Kind: "ios-runner-diagnostic", Bytes: raw, Metadata: map[string]string{"preparationId": r.PreparationID, "deviceId": r.DeviceID, "platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": providers.ProcessKey(r)}}}
	return result, nil
}
