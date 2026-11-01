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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/processgroup"
)

// DecoderStreamChunk carries bytes already read and authorized by the caller.
// Sequence is NetworkStreamChunk.sequence (per flow), not the event-log sequence.
type DecoderStreamChunk struct {
	FlowID     string `json:"flowId"`
	Sequence   string `json:"sequence"`
	Kind       string `json:"kind"`
	Direction  string `json:"direction"`
	Offset     string `json:"offset"`
	EvidenceID string `json:"evidenceId"`
	Hash       string `json:"hash"`
	Body       []byte `json:"bodyBase64"`
}

// DecoderStreamRequest is the dedicated decoder JSONL protocol, independent of
// the device bridge. Context is supplied only on init by the package host.
type DecoderStreamRequest struct {
	Type     string              `json:"type"`
	FlowID   string              `json:"flowId"`
	Flow     *contracts.Flow     `json:"flow,omitempty"`
	Context  json.RawMessage     `json:"context,omitempty"`
	Chunk    *DecoderStreamChunk `json:"chunk,omitempty"`
	Complete *bool               `json:"complete,omitempty"`
}

type DecoderStreamResponse struct {
	Type              string         `json:"type"`
	FlowID            string         `json:"flowId"`
	Sequence          string         `json:"sequence"`
	Pending           bool           `json:"pending"`
	Terminal          bool           `json:"terminal"`
	Complete          bool           `json:"complete"`
	SourceEvidenceIDs []string       `json:"sourceEvidenceIds"`
	Output            map[string]any `json:"output"`
}

// Written means stdin received bytes before a reply failed. A caller must not
// replay that request automatically, even though decoding has no device effect.
type DecoderStreamError struct {
	Written bool
	Cause   error
}

func (e *DecoderStreamError) Error() string {
	if e.Written {
		return "PLUGIN_DECODER_STREAM_REPLY_UNKNOWN: " + e.Cause.Error()
	}
	return e.Cause.Error()
}
func (e *DecoderStreamError) Unwrap() error { return e.Cause }

// DecoderStreamCursor validates materialized chunk identity and continuity.
// It cannot authorize a workspace or prove evidence ownership; that belongs to
// the caller that reads the immutable evidence before supplying these bytes.
type DecoderStreamCursor struct {
	flowID   string
	sequence int64
	offsets  map[string]int64
	evidence map[string]bool
}

func NewDecoderStreamCursor(flowID string) *DecoderStreamCursor {
	return &DecoderStreamCursor{flowID: flowID, offsets: map[string]int64{}, evidence: map[string]bool{}}
}
func (c *DecoderStreamCursor) Sequence() string           { return strconv.FormatInt(c.sequence, 10) }
func (c *DecoderStreamCursor) HasEvidence(id string) bool { return c.evidence[id] }
func (c *DecoderStreamCursor) Accept(chunk DecoderStreamChunk) error {
	sequence, err := strconv.ParseInt(chunk.Sequence, 10, 64)
	if err != nil || chunk.Sequence != strconv.FormatInt(sequence, 10) || sequence != c.sequence+1 || sequence > contracts.MaxNetworkStreamChunks {
		return errors.New("PLUGIN_DECODER_STREAM_SEQUENCE_GAP")
	}
	if chunk.FlowID != c.flowID || c.flowID == "" {
		return errors.New("PLUGIN_DECODER_STREAM_FLOW_MISMATCH")
	}
	if chunk.Direction != "request" && chunk.Direction != "response" || chunk.Kind != "body" && chunk.Kind != "websocket" {
		return errors.New("PLUGIN_DECODER_STREAM_CHUNK_INVALID")
	}
	offset, err := strconv.ParseInt(chunk.Offset, 10, 64)
	if err != nil || offset < 0 || chunk.Offset != strconv.FormatInt(offset, 10) {
		return errors.New("PLUGIN_DECODER_STREAM_OFFSET_INVALID")
	}
	if chunk.EvidenceID == "" || c.evidence[chunk.EvidenceID] || digest.Hash(chunk.Body) != chunk.Hash {
		return errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
	}
	if chunk.Kind == "body" {
		if offset != c.offsets[chunk.Direction] {
			return errors.New("PLUGIN_DECODER_STREAM_OFFSET_GAP")
		}
		if int64(len(chunk.Body)) > int64(contracts.MaxCapturedBodyBytes)-offset {
			return errors.New("PLUGIN_DECODER_STREAM_BODY_BUDGET_EXCEEDED")
		}
	} else if offset != 0 {
		return errors.New("PLUGIN_DECODER_STREAM_OFFSET_INVALID")
	}
	if chunk.Kind == "body" {
		c.offsets[chunk.Direction] += int64(len(chunk.Body))
	}
	c.evidence[chunk.EvidenceID], c.sequence = true, sequence
	return nil
}

type DecoderStream struct {
	Plugin          Installed
	manager         Manager
	command         *exec.Cmd
	input           io.WriteCloser
	output          chan []byte
	done            chan struct{}
	cancel          context.CancelFunc
	gate            chan struct{}
	schema          map[string]any
	flowID          string
	cursor          *DecoderStreamCursor
	mu              sync.Mutex
	terminal        error
	retirementError error
	stderr          *decoderStreamDiagnostics
}

func (m Manager) OpenDecoderStream(ctx context.Context, id, version, decoderID string, flow contracts.Flow, configuration []byte, started func(*DecoderStream) error) (*DecoderStream, DecoderStreamResponse, error) {
	m.Kind = "cli"
	p, release, err := m.Acquire(id, version)
	if err != nil {
		return nil, DecoderStreamResponse{}, err
	}
	var selected *Decoder
	for _, decoder := range p.Decoders {
		if decoder.ID == decoderID {
			value := decoder
			selected = &value
			break
		}
	}
	if selected == nil || selected.StreamCommand == "" {
		release()
		return nil, DecoderStreamResponse{}, errors.New("PLUGIN_DECODER_STREAM_NOT_DECLARED")
	}
	if flow.FlowID == "" {
		release()
		return nil, DecoderStreamResponse{}, errors.New("PLUGIN_DECODER_STREAM_FLOW_REQUIRED")
	}
	request := DecoderStreamRequest{Type: "init", FlowID: flow.FlowID, Flow: &flow}
	raw, err := json.Marshal(request)
	if err == nil {
		raw, err = materializeDecoderContext(p, *selected, raw, configuration)
	}
	if err != nil || len(raw)+1 > contracts.RPCRequestBytes {
		release()
		if err != nil {
			return nil, DecoderStreamResponse{}, err
		}
		return nil, DecoderStreamResponse{}, errors.New("PLUGIN_DECODER_STREAM_INPUT_TOO_LARGE")
	}
	root, err := os.OpenRoot(p.Directory)
	if err != nil {
		release()
		return nil, DecoderStreamResponse{}, err
	}
	file, err := root.Open(selected.SchemaPath)
	if err != nil {
		root.Close()
		release()
		return nil, DecoderStreamResponse{}, err
	}
	schemaBytes, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
	err = errors.Join(readErr, file.Close(), root.Close())
	var schema map[string]any
	if err != nil || len(schemaBytes) > 1<<20 || json.Unmarshal(schemaBytes, &schema) != nil || schema == nil {
		release()
		return nil, DecoderStreamResponse{}, errors.New("PLUGIN_DECODER_SCHEMA_INVALID")
	}
	life, cancel := context.WithCancel(ctx)
	entry := filepath.Join(p.Directory, p.Entrypoint)
	command, args := entry, strings.Fields(selected.StreamCommand)
	if p.Runtime != "" {
		command, args = p.Runtime, append([]string{entry}, args...)
	}
	cmd := exec.CommandContext(life, command, args...)
	cmd.Env = append(os.Environ(), "VILOX_STATE="+m.Root, "VILOX_PLUGIN_ROOT="+p.Directory)
	cmd.Dir = p.Directory
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		release()
		return nil, DecoderStreamResponse{}, err
	}
	stdout, writer, err := os.Pipe()
	if err != nil {
		input.Close()
		cancel()
		release()
		return nil, DecoderStreamResponse{}, err
	}
	cmd.Stdout = writer
	d := &DecoderStream{Plugin: p, manager: m, command: cmd, input: input, output: make(chan []byte, 1), done: make(chan struct{}), cancel: cancel, gate: make(chan struct{}, 1), schema: schema, flowID: flow.FlowID, cursor: NewDecoderStreamCursor(flow.FlowID), stderr: &decoderStreamDiagnostics{cancel: cancel, diagnostics: bridgeDiagnostics{limit: 64 << 10}}}
	cmd.Stderr = d.stderr
	if err = cmd.Start(); err != nil {
		input.Close()
		stdout.Close()
		writer.Close()
		cancel()
		release()
		return nil, DecoderStreamResponse{}, errors.New("PLUGIN_DECODER_STREAM_START_FAILED")
	}
	writer.Close()
	stopOutput := context.AfterFunc(life, func() { stdout.Close() })
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer stdout.Close()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), contracts.RPCResponseBytes+1)
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			if len(line)+1 > contracts.RPCResponseBytes {
				d.setError(errors.New("PLUGIN_DECODER_STREAM_OUTPUT_TOO_LARGE"))
				cancel()
				return
			}
			select {
			case d.output <- line:
			case <-life.Done():
				return
			default:
				d.setError(errors.New("PLUGIN_DECODER_STREAM_UNSOLICITED_OUTPUT"))
				cancel()
				return
			}
		}
		if scanner.Err() != nil && life.Err() == nil {
			code := "PLUGIN_DECODER_STREAM_OUTPUT_INVALID"
			if errors.Is(scanner.Err(), bufio.ErrTooLong) {
				code = "PLUGIN_DECODER_STREAM_OUTPUT_TOO_LARGE"
			}
			d.setError(errors.New(code))
			cancel()
		}
	}()
	go func() {
		defer close(d.done)
		defer release()
		waitErr := cmd.Wait()
		if err := processgroup.Retire(cmd.Process.Pid, cmd.ProcessState); err != nil {
			d.mu.Lock()
			d.retirementError = errors.New("PLUGIN_DECODER_STREAM_EXIT_UNCONFIRMED")
			d.mu.Unlock()
			d.setError(d.retirementError)
			cancel()
		} else if waitErr != nil {
			d.setError(errors.New("PLUGIN_DECODER_STREAM_EXECUTION_FAILED"))
		}
		input.Close()
		<-readDone
		stopOutput()
		cancel()
	}()
	// The owner persists the exact process birth before any decoder stdin.
	if started != nil {
		if err := started(d); err != nil {
			return nil, DecoderStreamResponse{}, errors.Join(err, d.Close())
		}
	}
	response, err := d.exchange(ctx, request, raw)
	if err != nil {
		d.Close()
		return nil, response, err
	}
	return d, response, nil
}

// Done closes only after the process group has been retired (or its failure
// recorded), stdout drained, and the package version lease released.
func (d *DecoderStream) Done() <-chan struct{} { return d.done }
func (d *DecoderStream) Err() error {
	select {
	case <-d.done:
		return d.err()
	default:
		return nil
	}
}
func (d *DecoderStream) ProcessID() int        { return d.command.Process.Pid }
func (d *DecoderStream) StderrTruncated() bool { return d.stderr.truncated() }
func (d *DecoderStream) setError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.terminal == nil {
		d.terminal = err
	}
}
func (d *DecoderStream) err() error {
	if d.stderr.truncated() {
		return errors.New("PLUGIN_DECODER_STREAM_STDERR_TRUNCATED")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.terminal != nil {
		return d.terminal
	}
	return errors.New("PLUGIN_DECODER_STREAM_CLOSED")
}
func (d *DecoderStream) Close() error {
	d.cancel()
	d.input.Close()
	<-d.done
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.retirementError
}
func (d *DecoderStream) Chunk(ctx context.Context, chunk DecoderStreamChunk) (DecoderStreamResponse, error) {
	return d.exchange(ctx, DecoderStreamRequest{Type: "chunk", FlowID: d.flowID, Chunk: &chunk}, nil)
}
func (d *DecoderStream) End(ctx context.Context, complete bool) (DecoderStreamResponse, error) {
	return d.exchange(ctx, DecoderStreamRequest{Type: "end", FlowID: d.flowID, Complete: &complete}, nil)
}

func (d *DecoderStream) exchange(ctx context.Context, request DecoderStreamRequest, encoded []byte) (DecoderStreamResponse, error) {
	var response DecoderStreamResponse
	select {
	case d.gate <- struct{}{}:
		defer func() { <-d.gate }()
	case <-ctx.Done():
		return response, ctx.Err()
	case <-d.done:
		return response, d.err()
	}
	written := false
	fail := func(err error) (DecoderStreamResponse, error) {
		return response, &DecoderStreamError{Written: written, Cause: errors.Join(err, d.Close())}
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	select {
	case <-d.done:
		return response, d.err()
	default:
	}
	if request.Chunk != nil {
		if err := d.cursor.Accept(*request.Chunk); err != nil {
			return fail(err)
		}
	}
	if encoded == nil {
		var err error
		encoded, err = json.Marshal(request)
		if err != nil {
			return fail(err)
		}
	}
	if len(encoded)+1 > contracts.RPCRequestBytes {
		return fail(errors.New("PLUGIN_DECODER_STREAM_INPUT_TOO_LARGE"))
	}
	stop := context.AfterFunc(ctx, func() { d.cancel(); d.input.Close() })
	defer stop()
	admission, err := d.manager.lock()
	if err != nil {
		return fail(err)
	}
	values, err := d.manager.registry()
	if err == nil {
		registered, exists := values[d.Plugin.ID]
		switch {
		case !exists:
			err = errors.New("PLUGIN_NOT_INSTALLED")
		case !registered.Enabled:
			err = errors.New("PLUGIN_DISABLED")
		case registered.Version != d.Plugin.Version:
			err = errors.New("PLUGIN_VERSION_CHANGED")
		case registered.Kind != "cli" || registered.Command != d.Plugin.Command:
			err = errors.New("PLUGIN_REGISTRY_INVALID")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		var n int
		n, err = d.input.Write(append(encoded, '\n'))
		written = n > 0
		if err == nil && n != len(encoded)+1 {
			err = io.ErrShortWrite
		}
	}
	unlock(admission)
	if err != nil {
		return fail(err)
	}
	var line []byte
	select {
	case line = <-d.output:
	case <-ctx.Done():
		return fail(ctx.Err())
	case <-d.done:
		select {
		case line = <-d.output:
		default:
			return fail(d.err())
		}
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(line, &envelope) != nil {
		return fail(errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID"))
	}
	for _, name := range []string{"pending", "terminal", "complete"} {
		raw, ok := envelope[name]
		if !ok || !bytes.Equal(raw, []byte("true")) && !bytes.Equal(raw, []byte("false")) {
			return fail(errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID"))
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(&response) != nil || decoder.Decode(new(any)) != io.EOF {
		return fail(errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID"))
	}
	if response.Type != request.Type || response.FlowID != d.flowID || response.Sequence != d.cursor.Sequence() || response.Output["flowId"] != d.flowID {
		return fail(errors.New("PLUGIN_DECODER_STREAM_RESPONSE_ID_MISMATCH"))
	}
	if contracts.ValidateJSONSchema(d.schema, response.Output) != nil {
		return fail(errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH"))
	}
	if response.SourceEvidenceIDs == nil {
		return fail(errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID"))
	}
	seen := map[string]bool{}
	for _, id := range response.SourceEvidenceIDs {
		if !d.cursor.HasEvidence(id) || seen[id] {
			return fail(errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID"))
		}
		seen[id] = true
	}
	if sections, ok := response.Output["sections"].([]any); ok {
		for _, section := range sections {
			if value, ok := section.(map[string]any); ok {
				if refs, ok := value["evidenceIds"].([]any); ok {
					for _, ref := range refs {
						id, ok := ref.(string)
						if !ok || !seen[id] {
							return fail(errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID"))
						}
					}
				}
			}
		}
	}
	partialStatus := response.Output["status"] == "partial" || response.Output["status"] == "error"
	if response.Complete && (!response.Terminal || response.Pending || request.Type != "end" || request.Complete == nil || !*request.Complete || response.Output["status"] != "decoded") || request.Type == "end" && (!response.Terminal || !*request.Complete && !partialStatus) || response.Terminal && response.Pending && !partialStatus {
		return fail(errors.New("PLUGIN_DECODER_STREAM_SETTLEMENT_INVALID"))
	}
	if d.stderr.truncated() {
		return fail(errors.New("PLUGIN_DECODER_STREAM_STDERR_TRUNCATED"))
	}
	if response.Terminal {
		if err := d.Close(); err != nil {
			return response, err
		}
	}
	return response, nil
}

// Diagnostics are not published as business output. Overflow is a protocol
// failure and cancels the child even if it never writes a stdout response.
type decoderStreamDiagnostics struct {
	diagnostics bridgeDiagnostics
	cancel      context.CancelFunc
}

func (d *decoderStreamDiagnostics) Write(body []byte) (int, error) {
	n, err := d.diagnostics.Write(body)
	if d.diagnostics.truncated() {
		d.cancel()
	}
	return n, err
}
func (d *decoderStreamDiagnostics) truncated() bool { return d.diagnostics.truncated() }
