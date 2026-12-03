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

// RunCommand executes one command declared by a CLI plugin and returns its JSON
// object result. The registry version and package lease cover the process.
func (m Manager) RunCommand(ctx context.Context, id, version, command string, input []byte) (Installed, map[string]any, error) {
	p, stdout, err := m.RunDeclared(ctx, id, version, command, nil, input)
	if err != nil {
		return p, nil, err
	}
	var output map[string]any
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	decoder.UseNumber()
	if err := decoder.Decode(&output); err != nil || output == nil || decoder.Decode(new(any)) != io.EOF {
		return p, nil, errors.New("PLUGIN_COMMAND_OUTPUT_INVALID")
	}
	return p, output, nil
}

// RunDeclared executes one declared command with optional argv arguments and
// returns raw stdout. Callers construct arguments from validated values; stdin
// remains the JSON contract shared with RunCommand.
func (m Manager) RunDeclared(ctx context.Context, id, version, command string, args []string, input []byte) (Installed, []byte, error) {
	if len(input) > contracts.RPCRequestBytes {
		return Installed{}, nil, errors.New("PLUGIN_COMMAND_INPUT_TOO_LARGE")
	}
	if command == "" || strings.Join(strings.Fields(command), " ") != command {
		return Installed{}, nil, errors.New("PLUGIN_COMMAND_INVALID")
	}
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return Installed{}, nil, errors.New("PLUGIN_COMMAND_ARGUMENT_INVALID")
		}
	}
	m.Kind = "cli"
	p, release, err := m.Acquire(id, version)
	if err != nil {
		return Installed{}, nil, err
	}
	defer release()
	declared := false
	for _, candidate := range p.Commands {
		if candidate.Name == command {
			declared = true
			break
		}
	}
	if !declared {
		return p, nil, errors.New("PLUGIN_COMMAND_NOT_DECLARED")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entry := filepath.Join(p.Directory, p.Entrypoint)
	binary, argv := entry, append(strings.Fields(command), args...)
	if p.Runtime != "" {
		binary, argv = p.Runtime, append([]string{entry}, argv...)
	}
	cmd := exec.CommandContext(ctx, binary, argv...)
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
			return p, nil, errors.New("PLUGIN_COMMAND_EXECUTION_FAILED")
		}
	}
	if stdout.exceeded {
		return p, nil, errors.New("PLUGIN_COMMAND_OUTPUT_TOO_LARGE")
	}
	if stderr.exceeded {
		return p, nil, errors.New("PLUGIN_COMMAND_STDERR_TRUNCATED")
	}
	if ctx.Err() != nil {
		code := "PLUGIN_COMMAND_CANCELLED"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "PLUGIN_COMMAND_DEADLINE_EXCEEDED"
		}
		return p, nil, fmt.Errorf("%s: %w", code, ctx.Err())
	}
	if runErr != nil {
		return p, nil, errors.New("PLUGIN_COMMAND_EXECUTION_FAILED")
	}
	return p, stdout.Bytes(), nil
}
