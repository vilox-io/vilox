package extensions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
)

type BridgeRequest struct {
	RequestID           string          `json:"requestId"`
	Operation           string          `json:"operation"`
	SessionID           string          `json:"sessionId,omitempty"`
	Mode                string          `json:"mode,omitempty"`
	Address             string          `json:"address,omitempty"`
	ExpectedSDKDeviceID string          `json:"expectedSDKDeviceId,omitempty"`
	Tool                string          `json:"tool,omitempty"`
	Params              json.RawMessage `json:"params,omitempty"`
	DeadlineAt          *time.Time      `json:"deadlineAt,omitempty"`
}

type DeviceTool struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Effect      string         `json:"effect"`
}
type BridgeFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	RPCCode *int   `json:"rpcCode,omitempty"`
}
type BridgeResponse struct {
	RequestID  string          `json:"requestId"`
	SessionID  string          `json:"sessionId,omitempty"`
	State      string          `json:"state,omitempty"`
	Address    string          `json:"address,omitempty"`
	Identity   map[string]any  `json:"identity,omitempty"`
	Tools      []DeviceTool    `json:"tools,omitempty"`
	Settlement string          `json:"settlement,omitempty"`
	Dispatched bool            `json:"dispatched"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *BridgeFailure  `json:"error,omitempty"`
}

// Bridge is a package-leased transport. Its caller owns authorization, native
// routing and durable request settlement before passing a request to Call.
// A process boundary is not an OS sandbox.
type Bridge struct {
	Plugin          Installed
	manager         Manager
	command         *exec.Cmd
	input           io.WriteCloser
	output          chan []byte
	done            chan struct{}
	cancel          context.CancelFunc
	gate            chan struct{}
	schema          map[string]any
	mu              sync.Mutex
	terminal        error
	retirementError error
	tools           []DeviceTool
	stderr          *bridgeDiagnostics
}

func (m Manager) OpenBridge(ctx context.Context, id, version, bridgeID string) (*Bridge, error) {
	m.Kind = "cli"
	plugin, release, err := m.Acquire(id, version)
	if err != nil {
		return nil, err
	}
	var contribution *DeviceBridge
	for _, candidate := range plugin.DeviceBridges {
		if candidate.ID == bridgeID {
			value := candidate
			contribution = &value
			break
		}
	}
	if contribution == nil {
		release()
		return nil, errors.New("PLUGIN_BRIDGE_NOT_DECLARED")
	}
	root, err := os.OpenRoot(plugin.Directory)
	if err != nil {
		release()
		return nil, err
	}
	file, err := root.Open(contribution.SchemaPath)
	if err != nil {
		root.Close()
		release()
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
	err = errors.Join(readErr, file.Close(), root.Close())
	var schema map[string]any
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &schema) != nil || schema == nil {
		release()
		return nil, errors.New("PLUGIN_BRIDGE_SCHEMA_INVALID")
	}
	life, cancel := context.WithCancel(ctx)
	entry := filepath.Join(plugin.Directory, plugin.Entrypoint)
	command, args := entry, strings.Fields(contribution.Command)
	if plugin.Runtime != "" {
		command, args = plugin.Runtime, append([]string{entry}, args...)
	}
	cmd := exec.CommandContext(life, command, args...)
	cmd.Env = append(os.Environ(), "VILOX_STATE="+m.Root, "VILOX_PLUGIN_ROOT="+plugin.Directory)
	cmd.Dir = plugin.Directory
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		release()
		return nil, err
	}
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		input.Close()
		cancel()
		release()
		return nil, err
	}
	cmd.Stdout = stdoutWriter
	diagnostics := &bridgeDiagnostics{limit: 64 << 10}
	cmd.Stderr = diagnostics
	b := &Bridge{Plugin: plugin, manager: m, command: cmd, input: input, output: make(chan []byte, 1), done: make(chan struct{}), cancel: cancel, gate: make(chan struct{}, 1), schema: schema, stderr: diagnostics}
	if err = cmd.Start(); err != nil {
		input.Close()
		stdout.Close()
		stdoutWriter.Close()
		cancel()
		release()
		return nil, errors.New("PLUGIN_BRIDGE_START_FAILED")
	}
	stdoutWriter.Close()
	stopOutput := context.AfterFunc(life, func() { stdout.Close() })
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer stdout.Close()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), contracts.RPCResponseBytes+1)
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			if len(line) > contracts.RPCResponseBytes {
				b.setError(errors.New("PLUGIN_BRIDGE_OUTPUT_TOO_LARGE"))
				cancel()
				break
			}
			select {
			case b.output <- line:
			case <-life.Done():
				break
			}
			if life.Err() != nil {
				break
			}
		}
		if scanner.Err() != nil {
			code := "PLUGIN_BRIDGE_OUTPUT_INVALID"
			if errors.Is(scanner.Err(), bufio.ErrTooLong) {
				code = "PLUGIN_BRIDGE_OUTPUT_TOO_LARGE"
			}
			b.setError(errors.New(code))
			cancel()
		}
	}()
	go func() {
		defer close(b.done)
		defer release()
		waitErr := cmd.Wait()
		if err := processgroup.Retire(cmd.Process.Pid, cmd.ProcessState); err != nil {
			b.mu.Lock()
			b.retirementError = errors.New("PLUGIN_BRIDGE_EXIT_UNCONFIRMED")
			b.mu.Unlock()
			b.setError(errors.New("PLUGIN_BRIDGE_EXIT_UNCONFIRMED"))
		} else if waitErr != nil {
			b.setError(errors.New("PLUGIN_BRIDGE_EXECUTION_FAILED"))
		}
		if diagnostics.truncated() {
			b.setError(errors.New("PLUGIN_BRIDGE_STDERR_TRUNCATED"))
		}
		input.Close()
		<-readDone
		stopOutput()
		cancel()
	}()
	return b, nil
}
func (b *Bridge) setError(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.terminal == nil {
		b.terminal = err
	}
}
func (b *Bridge) err() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.terminal != nil {
		return b.terminal
	}
	return errors.New("PLUGIN_BRIDGE_CLOSED")
}
func (b *Bridge) Close() error { b.cancel(); b.input.Close(); <-b.done; return b.errUnlessClean() }

// ProcessID is the actual process created under this package lease. It is
// process identity evidence, not proof that an SDK operation completed.
func (b *Bridge) ProcessID() int { return b.command.Process.Pid }

// StderrTruncated exposes diagnostic loss without returning raw process stderr.
func (b *Bridge) StderrTruncated() bool { return b.stderr.truncated() }
func (b *Bridge) errUnlessClean() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.retirementError
}

// EffectForTool deliberately treats absent or unrecognized metadata as unknown.
// Authority must grant mutation permission to both write and unknown effects.
func (b *Bridge) EffectForTool(id string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.tools {
		if t.ID == id && (t.Effect == "read" || t.Effect == "write") {
			return t.Effect
		}
	}
	return "unknown"
}

func (b *Bridge) Call(ctx context.Context, request BridgeRequest, progress func(BridgeResponse)) (BridgeResponse, error) {
	response := BridgeResponse{RequestID: request.RequestID, Settlement: "not_dispatched"}
	if request.RequestID == "" {
		return response, errors.New("PLUGIN_BRIDGE_REQUEST_ID_REQUIRED")
	}
	switch request.Operation {
	case "connect", "discover", "call", "lookup", "close":
	default:
		return response, errors.New("PLUGIN_BRIDGE_OPERATION_INVALID")
	}
	encoded, err := json.Marshal(request)
	if err != nil || len(encoded)+1 > contracts.RPCRequestBytes {
		return response, errors.New("PLUGIN_BRIDGE_INPUT_INVALID_OR_TOO_LARGE")
	}
	select {
	case b.gate <- struct{}{}:
		defer func() { <-b.gate }()
	case <-ctx.Done():
		return response, ctx.Err()
	case <-b.done:
		return response, b.err()
	}
	if ctx.Err() != nil {
		return response, ctx.Err()
	}
	if deadline, ok := ctx.Deadline(); ok && (request.DeadlineAt == nil || request.DeadlineAt.After(deadline)) {
		request.DeadlineAt = &deadline
		encoded, _ = json.Marshal(request)
	}
	if len(encoded)+1 > contracts.RPCRequestBytes {
		return response, errors.New("PLUGIN_BRIDGE_INPUT_INVALID_OR_TOO_LARGE")
	}
	stop := context.AfterFunc(ctx, func() { b.cancel(); b.input.Close() })
	defer stop()
	// Registry mutation and first-byte admission share one lock. It covers
	// only stdin writing, so disabling does not wait for the SDK response.
	admission, err := b.manager.lock()
	if err != nil {
		return response, err
	}
	values, err := b.manager.registry()
	if err == nil {
		registered, exists := values[b.Plugin.ID]
		switch {
		case !exists:
			err = errors.New("PLUGIN_NOT_INSTALLED")
		case !registered.Enabled:
			err = errors.New("PLUGIN_DISABLED")
		case registered.Version != b.Plugin.Version:
			err = errors.New("PLUGIN_VERSION_CHANGED")
		case registered.Kind != "cli" || registered.Command != b.Plugin.Command:
			err = errors.New("PLUGIN_REGISTRY_INVALID")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		unlock(admission)
		return response, err
	}
	written, err := b.input.Write(append(encoded, '\n'))
	unlock(admission)
	if written > 0 {
		response.Settlement = "unknown"
		response.Dispatched = true
	}
	fail := func(err error) (BridgeResponse, error) { b.cancel(); b.input.Close(); <-b.done; return response, err }
	if err != nil || written != len(encoded)+1 {
		return fail(errors.New("PLUGIN_BRIDGE_WRITE_FAILED"))
	}
	for {
		var line []byte
		select {
		case line = <-b.output:
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-b.done:
			select {
			case line = <-b.output:
			default:
				return response, b.err()
			}
		}
		var envelope map[string]any
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.UseNumber()
		if decoder.Decode(&envelope) != nil || decoder.Decode(new(any)) != io.EOF || contracts.ValidateJSONSchema(b.schema, envelope) != nil {
			return fail(errors.New("PLUGIN_BRIDGE_OUTPUT_SCHEMA_MISMATCH"))
		}
		var next BridgeResponse
		if json.Unmarshal(line, &next) != nil || next.RequestID != request.RequestID {
			return fail(errors.New("PLUGIN_BRIDGE_RESPONSE_ID_MISMATCH"))
		}
		if next.State == "listening" {
			if progress != nil {
				progress(next)
			}
			continue
		}
		if request.Operation == "call" || request.Operation == "lookup" {
			switch next.Settlement {
			case "completed", "unknown", "not_dispatched":
			default:
				return fail(errors.New("PLUGIN_BRIDGE_SETTLEMENT_INVALID"))
			}
			if next.Settlement == "not_dispatched" && next.Dispatched || next.Settlement != "not_dispatched" && !next.Dispatched {
				return fail(errors.New("PLUGIN_BRIDGE_SETTLEMENT_INVALID"))
			}
		}
		if len(next.Tools) > 0 {
			b.mu.Lock()
			b.tools = next.Tools
			b.mu.Unlock()
		}
		return next, nil
	}
}

type bridgeDiagnostics struct {
	mu       sync.Mutex
	limit    int
	size     int
	overflow bool
}

func (b *bridgeDiagnostics) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.size += len(p)
	if b.size > b.limit {
		b.overflow = true
	}
	return len(p), nil
}
func (b *bridgeDiagnostics) truncated() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.overflow }
