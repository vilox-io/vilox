package appsource

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/providers"
)

type recorder struct {
	dir     string
	journal *Journal
}

func closeRetiredChildren(ctx context.Context, s Snapshot) error {
	host, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return err
	}
	if host != s.Journal.Binding.Identity.HostBoot {
		return nil
	}
	for _, command := range s.Journal.Commands {
		if command.ChildrenClosed {
			continue
		}
		if command.Process == nil {
			return errors.New("APP_SOURCE_CHILD_IDENTITY_MISSING")
		}
		p := *command.Process
		current, exists, err := providers.ReadRuntimeProcess(p.PID)
		if err != nil {
			return err
		}
		if exists && current != p {
			return errors.New("APP_SOURCE_CHILD_IDENTITY_CHANGED")
		}
		if !exists {
			if !errors.Is(syscall.Kill(-p.PID, 0), syscall.ESRCH) {
				return errors.New("APP_SOURCE_CHILD_GROUP_UNCONFIRMED")
			}
			continue
		}
		// Only after exact remote transaction finality may the original local
		// waiter be retired. Never signal a reused PID or guessed process group.
		if err = syscall.Kill(-p.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		for {
			current, exists, err = providers.ReadRuntimeProcess(p.PID)
			if err != nil {
				return err
			}
			if exists && current != p {
				return errors.New("APP_SOURCE_CHILD_IDENTITY_CHANGED")
			}
			if !exists && errors.Is(syscall.Kill(-p.PID, 0), syscall.ESRCH) {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	return nil
}

func (r *recorder) save() error { return writeJSON(r.dir, "journal.json", r.journal) }

func (r *recorder) Transaction(kind string, fields map[string]string) error {
	if kind == "" || len(fields) == 0 || len(fields) > 16 || r.journal.Transactions[kind] != nil {
		return errors.New("APP_SOURCE_TRANSACTION_INVALID_OR_REPEATED")
	}
	copy := make(map[string]string, len(fields))
	for k, v := range fields {
		if k == "" || len(k) > 100 || v == "" || len(v) > 1024 {
			return errors.New("APP_SOURCE_TRANSACTION_INVALID")
		}
		copy[k] = v
	}
	r.journal.Transactions[kind] = copy
	return r.save()
}

type boundedOutput struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	keep := min(n, b.limit-b.Len())
	if keep > 0 {
		_, _ = b.Buffer.Write(p[:keep])
	}
	if keep < n {
		b.overflow = true
	}
	return n, nil
}

func (r *recorder) Run(ctx context.Context, c providers.Command) ([]byte, error) {
	return r.run(ctx, c, bytes.NewReader(c.Stdin))
}

func (r *recorder) RunFile(ctx context.Context, c providers.Command, path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("APP_SOURCE_INPUT_FILE_INVALID")
	}
	return r.run(ctx, c, f)
}

func (r *recorder) run(ctx context.Context, c providers.Command, input io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Tool == "" || len(r.journal.Commands) >= 16 {
		return nil, errors.New("APP_SOURCE_COMMAND_BUDGET")
	}
	used := 0
	for _, prior := range r.journal.Commands {
		used += len(prior.Stdout) + len(prior.Stderr)
	}
	remaining := (4 << 20) - used
	if remaining < 64<<10 {
		return nil, errors.New("APP_SOURCE_OUTPUT_BUDGET")
	}
	limit := c.OutputLimit
	if limit <= 0 {
		limit = 1 << 20
	}
	limit = min(limit, remaining-(32<<10))
	out, stderr := &boundedOutput{limit: limit}, &boundedOutput{limit: 32 << 10}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	command := CommandResult{Number: len(r.journal.Commands) + 1, Tool: c.Tool, Args: append([]string{}, c.Args...), IntentAt: now(), ExitCode: -1}
	r.journal.Commands = append(r.journal.Commands, command)
	index := len(r.journal.Commands) - 1
	// No external command is started until its intent is durable.
	if err := r.save(); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, c.Tool, c.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = input
	cmd.Stdout, cmd.Stderr = out, stderr
	cmd.WaitDelay = 500 * time.Millisecond
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		default:
			cmd.Env = append(cmd.Env, env)
		}
	}
	startErr := cmd.Start()
	var waitErr error
	if startErr == nil {
		process, exists, err := providers.ReadRuntimeProcess(cmd.Process.Pid)
		if err == nil && exists {
			command.Process = &process
		}
		// Failure to save the exact child does not authorize a replacement run.
		r.journal.Commands[index] = command
		if err = r.save(); err != nil {
			_ = cmd.Wait()
			return nil, err
		}
		waitErr = cmd.Wait()
	} else {
		waitErr = startErr
	}
	command.FinishedAt = now()
	command.Stdout, command.Stderr = append([]byte(nil), out.Bytes()...), append([]byte(nil), stderr.Bytes()...)
	command.OutputComplete = !out.overflow && !stderr.overflow && !errors.Is(waitErr, exec.ErrWaitDelay)
	command.ChildrenClosed = startErr != nil
	if startErr == nil {
		command.ExitCode = cmd.ProcessState.ExitCode()
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			command.Signal = status.Signal().String()
		}
		// The original process group must have no remaining producer. A parent
		// exit alone is insufficient when a tool left a child behind.
		command.ChildrenClosed = errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.ESRCH)
	}
	// Capture completion once, before persisting it. A later caller deadline
	// must not make the returned error disagree with the original journal.
	contextErr := ctx.Err()
	var failure *providers.CommandError
	if waitErr != nil || contextErr != nil || !command.OutputComplete || !command.ChildrenClosed || c.RequireEmptyStderr && len(command.Stderr) != 0 {
		failure = &providers.CommandError{ExitCode: command.ExitCode, ContextErr: contextErr, Stdout: command.Stdout, Stderr: command.Stderr, OutputComplete: command.OutputComplete}
		if status, ok := func() (syscall.WaitStatus, bool) {
			if cmd.ProcessState == nil {
				return 0, false
			}
			s, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
			return s, ok
		}(); ok && status.Signaled() {
			failure.Signal = status.Signal()
		}
		command.ErrorCode = "APP_COMMAND_RESULT_UNCONFIRMED"
		if contextErr != nil {
			command.ErrorCode = failure.Error()
		}
	}
	r.journal.Commands[index] = command
	if err := r.save(); err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, failure
	}
	return command.Stdout, nil
}
