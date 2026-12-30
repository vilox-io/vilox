package extensions

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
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

	"github.com/vilox-io/vilox-device/processgroup"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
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

func (codes processCodes) cancellation(err error) error {
	code := codes.cancelled
	if errors.Is(err, context.DeadlineExceeded) {
		code = codes.deadline
	}
	return fmt.Errorf("%s: %w", code, err)
}

func isolatedEnvironment(home string) []string {
	return []string{
		"PATH=/usr/bin:/bin:/usr/sbin", "HOME=" + home, "TMPDIR=" + home,
		"LANG=en_US.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "PYTHONNOUSERSITE=1",
	}
}

func (e Executor) prepareProcess(ctx context.Context, p Installed, argv []string, codes processCodes) (*preparedProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, codes.cancellation(err)
	}
	settingsEnv, err := e.settingsEnvironment(ctx, p)
	if err != nil {
		return nil, err
	}
	var resolved map[string]string
	if e.Env != nil {
		resolved, err = e.Env(ctx)
		if err != nil {
			return nil, err
		}
	}
	// Only keys the plugin declared in requires.env reach its process. The
	// rest of the workspace credential store stays invisible to it. Required
	// keys that are not configured fail closed before the process starts.
	injected := NarrowEnv(p, resolved)
	if missing := MissingRequiredEnv(p, resolved); len(missing) != 0 {
		return nil, errors.New("PLUGIN_REQUIRES_ENV_MISSING: " + strings.Join(missing, ","))
	}
	internal := []string{"VILOX_STATE=" + e.Root, "VILOX_PLUGIN_ROOT=" + p.Directory}
	if settingsEnv != "" {
		internal = append(internal, settingsEnv)
	}
	var base []string
	if p.Isolation != nil {
		// No inherited interpreter paths, user site packages or shell credentials.
		home := filepath.Join(pluginsDirectory(e.Root), ".runtime", p.ID, p.Version, fmt.Sprintf("%x", sha256.Sum256([]byte(e.WorkspaceID))))
		if err := os.MkdirAll(home, 0700); err != nil {
			return nil, err
		}
		base = isolatedEnvironment(home)
	} else {
		base = envvars.StripInternal(os.Environ())
	}
	if e.WorkspaceID != "" && p.Requires != nil {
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
	return newPluginProcess(ctx, p, argv, envvars.Merge(base, injected, internal), codes), nil
}

func newPluginProcess(ctx context.Context, p Installed, argv, env []string, codes processCodes) *preparedProcess {
	life, cancel := context.WithCancel(ctx)
	entry := filepath.Join(p.Directory, p.Entrypoint)
	binary, args := entry, argv
	if p.Runtime != "" {
		binary, args = p.Runtime, append([]string{entry}, argv...)
	}
	cmd := exec.CommandContext(life, binary, args...)
	cmd.Env = env
	cmd.Dir = p.Directory
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = processExitGrace
	stderr := &decoderBuffer{limit: 64 << 10, cancel: cancel}
	cmd.Stderr = stderr
	return &preparedProcess{cmd: cmd, cancel: cancel, stderr: stderr, codes: codes}
}

func (e Executor) execute(ctx context.Context, p Installed, argv []string, input []byte, codes processCodes) ([]byte, error) {
	proc, err := e.prepareProcess(ctx, p, argv, codes)
	if err != nil {
		return nil, err
	}
	return proc.run(ctx, input)
}

func (proc *preparedProcess) run(ctx context.Context, input []byte) ([]byte, error) {
	defer proc.cancel()
	proc.cmd.Stdin = bytes.NewReader(input)
	stdout := &decoderBuffer{limit: contracts.RPCResponseBytes, cancel: proc.cancel}
	proc.cmd.Stdout = stdout
	runErr := proc.cmd.Run()
	if err := proc.finish(ctx, stdout.exceeded); err != nil {
		return nil, err
	}
	if runErr != nil {
		return nil, processExecutionError(proc.codes.failed, proc.stderr.Bytes())
	}
	return stdout.Bytes(), nil
}

func (proc *preparedProcess) finish(ctx context.Context, outputExceeded bool) error {
	if proc.cmd.Process != nil {
		if err := processgroup.Stop(proc.cmd.Process.Pid); err != nil {
			return errors.New(proc.codes.failed)
		}
	}
	if outputExceeded {
		return errors.New(proc.codes.outputTooLarge)
	}
	if proc.stderr.exceeded {
		return errors.New(proc.codes.stderrTruncated)
	}
	if err := ctx.Err(); err != nil {
		return proc.codes.cancellation(err)
	}
	return nil
}

func processExecutionError(code string, stderr []byte) error {
	if match := pluginDiagnostic.FindSubmatch(stderr); match != nil {
		return fmt.Errorf("%s: %s", code, match[1])
	}
	return errors.New(code)
}

func (e Executor) executeStream(ctx context.Context, p Installed, argv []string, codes processCodes, exchange func(io.Writer, *bufio.Scanner) (bool, error)) error {
	proc, err := e.prepareProcess(ctx, p, argv, codes)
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
	// Descendants can keep either pipe open after the decoder exits. Unblock
	// the exchange on cancellation so Wait and group cleanup can run.
	signal := proc.cmd.Cancel
	proc.cmd.Cancel = func() error {
		err := signal()
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}
	if err := proc.cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return codes.cancellation(ctx.Err())
		}
		return errors.New(codes.failed)
	}
	budget := &decoderStreamBudgetReader{reader: stdout, remaining: contracts.RPCResponseBytes}
	scanner := bufio.NewScanner(budget)
	scanner.Buffer(make([]byte, 4096), contracts.RPCResponseBytes)
	terminal, handleErr := exchange(stdin, scanner)
	_ = stdin.Close()
	// A decoder must exit after the terminal frame. Keep the caller's
	// deadline in force and only allow a short grace period for shutdown.
	stop := time.AfterFunc(processExitGrace, proc.cancel)
	// Include bytes already buffered with the terminal frame.
	if terminal && (scanner.Scan() || scanner.Err() != nil) {
		handleErr = errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
	}
	_ = stdout.Close()
	// EOF before a terminal frame can be a plugin exit with a diagnostic.
	if errors.Is(handleErr, io.EOF) {
		handleErr = nil
	} else if handleErr != nil || !terminal {
		proc.cancel()
	}
	runErr := proc.cmd.Wait()
	stop.Stop()
	if err := proc.finish(ctx, errors.Is(handleErr, errDecoderStreamOutputLimit)); err != nil {
		return err
	}
	if handleErr != nil {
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
