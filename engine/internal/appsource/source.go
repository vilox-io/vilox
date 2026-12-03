// Package appsource retains one Authority-admitted App operation across the
// lifetimes of its RPC and Engine. It never opens the Engine Store or chooses
// another operation. A source is prepared once, dispatched once, and exits.
package appsource

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
)

type Spec struct {
	SourceID    string               `json:"sourceId"`
	OperationID string               `json:"operationId"`
	WorkspaceID string               `json:"workspaceId"`
	RequestHash string               `json:"requestHash"`
	Deadline    string               `json:"deadline"`
	Device      contracts.Device     `json:"device"`
	Request     providers.AppRequest `json:"request"`
}

type Result struct {
	Outcome   string `json:"outcome"`
	ErrorCode string `json:"errorCode,omitempty"`
	At        string `json:"at"`
}

type Execute func(context.Context, Spec, providers.AppCommands) error

// Run is the internal one-shot executable entrypoint. It never consumes a job
// twice, and every mutating command crosses AppCommands.
func Run(dir string, readyFD int, execute Execute) error {
	owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("APP_SOURCE_OWNER_EXISTS")
	}
	defer owner.Close()
	if err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	// A late process is permanently barred by a pre-dispatch closure, even if
	// its launch raced the old Engine's disappearance.
	var gate string
	if err = readJSON(dir, "gate.json", &gate); err != nil {
		return err
	}
	if gate == "closed" {
		return nil
	}
	var spec Spec
	if err = readJSON(dir, "job.json", &spec); err != nil {
		return err
	}
	deadline, err := time.Parse(time.RFC3339Nano, spec.Deadline)
	if err != nil {
		return err
	}
	ready := os.NewFile(uintptr(readyFD), "app-source-ready")
	if ready == nil {
		return errors.New("APP_SOURCE_READY_FD_REQUIRED")
	}
	_, err = ready.Write([]byte{1})
	ready.Close()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	dispatched := false
	for !dispatched {
		err = withGate(ctx, dir, func(gate string) (string, error) {
			if gate == "closed" {
				return gate, errors.New("APP_SOURCE_CLOSED_BEFORE_DISPATCH")
			}
			if ctx.Err() != nil {
				return "closed", ctx.Err()
			}
			if gate == "permitted" {
				dispatched = true
				return "dispatched", nil
			}
			if gate != "prepared" {
				return gate, errors.New("APP_SOURCE_GATE_INVALID")
			}
			return gate, nil
		})
		if err != nil {
			return err
		}
		if !dispatched {
			time.Sleep(10 * time.Millisecond)
		}
	}
	result := Result{Outcome: "ok", At: now()}
	if effectErr := execute(ctx, spec, runner{spec: spec}); effectErr != nil {
		result.Outcome = "failed"
		result.ErrorCode = operationErrorCode(effectErr)
	}
	return writeJSON(dir, "result.json", result)
}

func operationErrorCode(err error) string {
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return "APP_OPERATION_FAILED"
}
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func readJSON(dir, name string, value any) error {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		return errors.New("APP_SOURCE_RECORD_BUDGET")
	}
	return contracts.DecodeJSON(raw, value)
}

func writeJSON(dir, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 8<<20 {
		return errors.New("APP_SOURCE_RECORD_BUDGET")
	}
	f, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func withGate(ctx context.Context, dir string, change func(string) (string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "gate.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if err = ctx.Err(); err != nil {
		return err
	}
	var gate string
	if err = readJSON(dir, "gate.json", &gate); err != nil {
		return err
	}
	next, actionErr := change(gate)
	if next != gate {
		if err = writeJSON(dir, "gate.json", next); err != nil {
			return err
		}
	}
	return actionErr
}
