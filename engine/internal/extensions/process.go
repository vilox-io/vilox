package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/processgroup"
)

// processCodes names the failures a declared plugin contribution can report.
// Command and decoder keep distinct public codes for the same subprocess steps.
type processCodes struct {
	outputTooLarge  string
	stderrTruncated string
	cancelled       string
	deadline        string
	failed          string
}

func (m Manager) execute(ctx context.Context, p Installed, argv []string, input []byte, codes processCodes) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entry := filepath.Join(p.Directory, p.Entrypoint)
	binary, args := entry, argv
	if p.Runtime != "" {
		binary, args = p.Runtime, append([]string{entry}, argv...)
	}
	resolved := map[string]string{}
	if m.Env != nil {
		values, err := m.Env(ctx)
		if err != nil {
			return nil, err
		}
		resolved = values
	}
	// Only keys the plugin declared in requires.env reach its process. The
	// rest of the workspace credential store stays invisible to it. Required
	// keys that are not configured fail closed before the process starts.
	injected := NarrowEnv(p, resolved)
	if missing := MissingRequiredEnv(p, resolved); len(missing) != 0 {
		return nil, errors.New("PLUGIN_REQUIRES_ENV_MISSING: " + strings.Join(missing, ","))
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = envvars.Merge(envvars.StripInternal(os.Environ()), injected, []string{"VILOX_STATE=" + m.Root, "VILOX_PLUGIN_ROOT=" + p.Directory})
	cmd.Dir, cmd.Stdin = p.Directory, bytes.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	stdout := &decoderBuffer{limit: contracts.RPCResponseBytes, cancel: cancel}
	stderr := &decoderBuffer{limit: 64 << 10, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := cmd.Run()
	if cmd.Process != nil {
		if err := processgroup.Stop(cmd.Process.Pid); err != nil {
			return nil, errors.New(codes.failed)
		}
	}
	if stdout.exceeded {
		return nil, errors.New(codes.outputTooLarge)
	}
	if stderr.exceeded {
		return nil, errors.New(codes.stderrTruncated)
	}
	if ctx.Err() != nil {
		code := codes.cancelled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = codes.deadline
		}
		return nil, fmt.Errorf("%s: %w", code, ctx.Err())
	}
	if runErr != nil {
		return nil, errors.New(codes.failed)
	}
	return stdout.Bytes(), nil
}
