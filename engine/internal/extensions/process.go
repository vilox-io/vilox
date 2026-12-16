package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/processgroup"
)

const processExitGrace = 250 * time.Millisecond

// Only the explicit SDK diagnostic is public. Other stderr can contain private inputs.
var pluginDiagnostic = regexp.MustCompile(`^VILOX_PLUGIN_ERROR=([A-Z][A-Z0-9_]{1,95})\n?$`)

// processCodes names the failures a declared plugin contribution can report.
// Command and decoder keep distinct public codes for the same subprocess steps.
type processCodes struct {
	outputTooLarge  string
	stderrTruncated string
	cancelled       string
	deadline        string
	failed          string
}

type preparedProcess struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	stderr *decoderBuffer
	codes  processCodes
}

func (m Manager) prepareProcess(ctx context.Context, p Installed, argv []string, codes processCodes) (*preparedProcess, error) {
	settingsEnv, err := m.settingsEnvironment(ctx, p)
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	entry := filepath.Join(p.Directory, p.Entrypoint)
	binary, args := entry, argv
	if p.Runtime != "" {
		binary, args = p.Runtime, append([]string{entry}, argv...)
	}
	resolved := map[string]string{}
	if m.Env != nil {
		values, err := m.Env(life)
		if err != nil {
			cancel()
			return nil, err
		}
		resolved = values
	}
	// Only keys the plugin declared in requires.env reach its process. The
	// rest of the workspace credential store stays invisible to it. Required
	// keys that are not configured fail closed before the process starts.
	injected := NarrowEnv(p, resolved)
	if missing := MissingRequiredEnv(p, resolved); len(missing) != 0 {
		cancel()
		return nil, errors.New("PLUGIN_REQUIRES_ENV_MISSING: " + strings.Join(missing, ","))
	}
	cmd := exec.CommandContext(life, binary, args...)
	internal := []string{"VILOX_STATE=" + m.Root, "VILOX_PLUGIN_ROOT=" + p.Directory}
	if settingsEnv != "" {
		internal = append(internal, settingsEnv)
	}
	base := envvars.StripInternal(os.Environ())
	if m.WorkspaceID != "" && p.Requires != nil {
		// An optional credential absent from this application must also be
		// absent in the child, even if the launcher exported the same name.
		secretKeys := make(map[string]bool)
		for _, variable := range p.Requires.Env {
			if variable.Secret {
				secretKeys[variable.Key] = true
			}
		}
		base = slices.DeleteFunc(base, func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return secretKeys[name]
		})
	}
	cmd.Env = envvars.Merge(base, injected, internal)
	cmd.Dir = p.Directory
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = processExitGrace
	stderr := &decoderBuffer{limit: 64 << 10, cancel: cancel}
	cmd.Stderr = stderr
	return &preparedProcess{cmd: cmd, cancel: cancel, stderr: stderr, codes: codes}, nil
}

func (m Manager) execute(ctx context.Context, p Installed, argv []string, input []byte, codes processCodes) ([]byte, error) {
	proc, err := m.prepareProcess(ctx, p, argv, codes)
	if err != nil {
		return nil, err
	}
	defer proc.cancel()
	proc.cmd.Stdin = bytes.NewReader(input)
	stdout := &decoderBuffer{limit: contracts.RPCResponseBytes, cancel: proc.cancel}
	proc.cmd.Stdout = stdout
	runErr := proc.cmd.Run()
	if proc.cmd.Process != nil {
		if err := processgroup.Stop(proc.cmd.Process.Pid); err != nil {
			return nil, errors.New(proc.codes.failed)
		}
	}
	if stdout.exceeded {
		return nil, errors.New(proc.codes.outputTooLarge)
	}
	if proc.stderr.exceeded {
		return nil, errors.New(proc.codes.stderrTruncated)
	}
	if ctx.Err() != nil {
		code := proc.codes.cancelled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = proc.codes.deadline
		}
		return nil, fmt.Errorf("%s: %w", code, ctx.Err())
	}
	if runErr != nil {
		return nil, processExecutionError(proc.codes.failed, proc.stderr.Bytes())
	}
	return stdout.Bytes(), nil
}

func processExecutionError(code string, stderr []byte) error {
	if match := pluginDiagnostic.FindSubmatch(stderr); match != nil {
		return fmt.Errorf("%s: %s", code, match[1])
	}
	return errors.New(code)
}

func (m Manager) executeStream(ctx context.Context, p Installed, argv []string, codes processCodes, exchange func(io.Writer, io.Reader) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		code := codes.cancelled
		if errors.Is(err, context.DeadlineExceeded) {
			code = codes.deadline
		}
		return fmt.Errorf("%s: %w", code, err)
	}
	proc, err := m.prepareProcess(ctx, p, argv, codes)
	if err != nil {
		return err
	}
	defer proc.cancel()
	stdout, err := proc.cmd.StdoutPipe()
	if err != nil {
		return errors.New(codes.failed)
	}
	stdin, err := proc.cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return errors.New(codes.failed)
	}
	if err := proc.cmd.Start(); err != nil {
		return errors.New(codes.failed)
	}
	terminal, handleErr := exchange(stdin, stdout)
	_ = stdin.Close()
	_ = stdout.Close()
	if handleErr != nil || !terminal {
		proc.cancel()
	}
	// A decoder must exit after the terminal frame. Keep the caller's
	// deadline in force and only allow a short grace period for shutdown.
	stop := time.AfterFunc(processExitGrace, proc.cancel)
	runErr := proc.cmd.Wait()
	stop.Stop()
	if proc.cmd.Process != nil {
		if err := processgroup.Stop(proc.cmd.Process.Pid); err != nil {
			return errors.New(codes.failed)
		}
	}
	if errors.Is(handleErr, errDecoderStreamOutputLimit) {
		return errors.New(codes.outputTooLarge)
	}
	if proc.stderr.exceeded {
		return errors.New(codes.stderrTruncated)
	}
	if err := ctx.Err(); err != nil {
		code := codes.cancelled
		if errors.Is(err, context.DeadlineExceeded) {
			code = codes.deadline
		}
		return fmt.Errorf("%s: %w", code, err)
	}
	if handleErr != nil {
		if errors.Is(handleErr, io.EOF) {
			if runErr != nil {
				return processExecutionError(codes.failed, proc.stderr.Bytes())
			}
			return errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
		}
		return handleErr
	}
	if runErr != nil {
		return processExecutionError(codes.failed, proc.stderr.Bytes())
	}
	if !terminal {
		return errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
	}
	return nil
}
