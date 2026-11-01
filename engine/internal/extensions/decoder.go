package extensions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
)

// Decode executes one explicitly declared contribution. Registry version,
// enablement and the package lease cover the entire process lifetime.
// This is a local subprocess boundary, not an OS sandbox.
func (m Manager) Decode(ctx context.Context, id, version, decoderID string, input, configuration []byte) (Installed, map[string]any, error) {
	if len(input) > contracts.RPCRequestBytes {
		return Installed{}, nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
	}
	m.Kind = "cli"
	p, release, err := m.Acquire(id, version)
	if err != nil {
		return Installed{}, nil, err
	}
	defer release()
	var selected *Decoder
	for _, decoder := range p.Decoders {
		if decoder.ID == decoderID {
			selected = &decoder
			break
		}
	}
	if selected == nil {
		return p, nil, errors.New("PLUGIN_DECODER_NOT_DECLARED")
	}
	input, err = materializeDecoderContext(p, *selected, input, configuration)
	if err != nil {
		return p, nil, err
	}
	if len(input) > contracts.RPCRequestBytes {
		return p, nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
	}
	root, err := os.OpenRoot(p.Directory)
	if err != nil {
		return p, nil, err
	}
	defer root.Close()
	file, err := root.Open(selected.SchemaPath)
	if err != nil {
		return p, nil, err
	}
	schemaBytes, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
	err = errors.Join(readErr, file.Close())
	if err != nil || len(schemaBytes) > 1<<20 {
		return p, nil, errors.New("PLUGIN_DECODER_SCHEMA_INVALID")
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaBytes, &schema); err != nil || schema == nil {
		return p, nil, errors.New("PLUGIN_DECODER_SCHEMA_INVALID")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entry := filepath.Join(p.Directory, p.Entrypoint)
	command, args := entry, strings.Fields(selected.Command)
	if p.Runtime != "" {
		command, args = p.Runtime, append([]string{entry}, args...)
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = append(os.Environ(), "VILOX_STATE="+m.Root, "VILOX_PLUGIN_ROOT="+p.Directory)
	cmd.Dir, cmd.Stdin = p.Directory, bytes.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	stdout := &decoderBuffer{limit: contracts.RPCResponseBytes, cancel: cancel}
	stderr := &decoderBuffer{limit: 64 << 10, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := cmd.Run()
	if cmd.Process != nil {
		if err := processgroup.Retire(cmd.Process.Pid, cmd.ProcessState); err != nil {
			return p, nil, errors.New("PLUGIN_DECODER_PROCESS_EXIT_UNCONFIRMED")
		}
	}
	if stdout.exceeded {
		return p, nil, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	if stderr.exceeded {
		return p, nil, errors.New("PLUGIN_DECODER_STDERR_TRUNCATED")
	}
	if ctx.Err() != nil {
		code := "PLUGIN_DECODER_CANCELLED"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "PLUGIN_DECODER_DEADLINE_EXCEEDED"
		}
		return p, nil, fmt.Errorf("%s: %w", code, ctx.Err())
	}
	if runErr != nil {
		return p, nil, errors.New("PLUGIN_DECODER_EXECUTION_FAILED")
	}
	var output map[string]any
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.UseNumber()
	if err := decoder.Decode(&output); err != nil || output == nil || decoder.Decode(new(any)) != io.EOF {
		return p, nil, errors.New("PLUGIN_DECODER_OUTPUT_INVALID")
	}
	if err := contracts.ValidateJSONSchema(schema, output); err != nil {
		return p, nil, errors.New("PLUGIN_DECODER_OUTPUT_SCHEMA_MISMATCH")
	}
	return p, output, nil
}

type decoderBuffer struct {
	buffer   bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *decoderBuffer) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.buffer.Len() {
		n, _ := b.buffer.Write(data[:b.limit-b.buffer.Len()])
		b.exceeded = true
		b.cancel()
		return n, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	return b.buffer.Write(data)
}

func (b *decoderBuffer) Bytes() []byte { return b.buffer.Bytes() }
