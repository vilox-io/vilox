package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCommandProcessHelper(t *testing.T) {
	if os.Getenv("VILOX_COMMAND_PROCESS_TEST") != "1" {
		return
	}
	arguments := []string{}
	for index, argument := range os.Args {
		if argument == "--" {
			arguments = os.Args[index+1:]
			break
		}
	}
	if len(arguments) < 1 {
		os.Exit(80)
	}
	switch arguments[0] {
	case "exit":
		input, _ := io.ReadAll(os.Stdin)
		fmt.Fprint(os.Stdout, "stdout-secret ", string(input), " ", strings.Join(arguments[1:], " "))
		fmt.Fprint(os.Stderr, "stderr-secret ", string(input), " ", strings.Join(arguments[1:], " "))
		os.Exit(7)
	case "diagnostic-overflow":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 65537))
		os.Exit(7)
	case "wait":
		if len(arguments) != 2 || os.WriteFile(arguments[1], []byte("ready"), 0600) != nil {
			os.Exit(81)
		}
		for {
			time.Sleep(time.Hour)
		}
	case "signal":
		process, err := os.FindProcess(os.Getpid())
		if err != nil || process.Kill() != nil {
			os.Exit(82)
		}
	case "success":
		fmt.Fprint(os.Stdout, "exact successful output\n")
		fmt.Fprint(os.Stderr, "successful-stderr-secret")
		os.Exit(0)
	case "output":
		if len(arguments) != 2 {
			os.Exit(84)
		}
		count, err := strconv.Atoi(arguments[1])
		if err != nil || count < 1 || count > 8<<20 {
			os.Exit(85)
		}
		_, _ = io.WriteString(os.Stdout, strings.Repeat("x", count))
		os.Exit(0)
	default:
		os.Exit(83)
	}
}

func commandFixture(t *testing.T, arguments ...string) Command {
	t.Helper()
	t.Setenv("VILOX_COMMAND_PROCESS_TEST", "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Command{Tool: executable, Args: append([]string{"-test.run=^TestCommandProcessHelper$", "--"}, arguments...), Timeout: 10 * time.Second}
}

func commandFailure(t *testing.T, err error) *CommandError {
	t.Helper()
	var failure *CommandError
	if !errors.As(err, &failure) {
		t.Fatalf("expected typed command failure, got %T", err)
	}
	return failure
}

func TestCommandExitPreservesStatusWithoutExposingCommandMaterial(t *testing.T) {
	command := commandFixture(t, "exit", "argument-secret")
	command.Stdin = []byte("stdin-secret")
	out, err := Run(context.Background(), command)
	failure := commandFailure(t, err)
	if len(out) != 0 || failure.ExitCode != 7 || failure.Signal != nil || failure.ContextErr != nil || failure.Error() != "PLATFORM_COMMAND_FAILED" {
		t.Fatalf("unexpected command status: code=%d signal=%v context=%v public=%s", failure.ExitCode, failure.Signal, failure.ContextErr, failure.Error())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || !errors.Is(err, exit) || errors.Unwrap(failure) != exit {
		t.Fatal("original process cause was not retained")
	}
	for _, secret := range []string{command.Tool, "argument-secret", "stdin-secret", "stdout-secret", "stderr-secret"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatal("command material escaped through public error")
		}
	}
	if len(exit.Stderr) != 0 {
		t.Fatal("discarded stderr was unexpectedly retained")
	}
}

func TestCommandSignalPreservesKernelTermination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows process termination has no POSIX signal")
	}
	_, err := Run(context.Background(), commandFixture(t, "signal"))
	failure := commandFailure(t, err)
	var exit *exec.ExitError
	if failure.ExitCode != -1 || failure.Signal != syscall.SIGKILL || failure.ContextErr != nil || !errors.As(err, &exit) {
		t.Fatalf("kernel termination not preserved: code=%d signal=%v context=%v", failure.ExitCode, failure.Signal, failure.ContextErr)
	}
}

func awaitCommandReady(t *testing.T, ready string, result <-chan error) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if raw, err := os.ReadFile(ready); err == nil && string(raw) == "ready" {
			return
		}
		select {
		case err := <-result:
			t.Fatalf("fixture exited before readiness: %T", err)
		case <-deadline.C:
			t.Fatal("fixture never published readiness")
		case <-ticker.C:
		}
	}
}

func TestCommandCancellationPreservesContextAndActualProcessExit(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	command := commandFixture(t, "wait", ready)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() { _, err := Run(ctx, command); result <- err }()
	awaitCommandReady(t, ready, result)
	cancel()
	select {
	case err := <-result:
		failure := commandFailure(t, err)
		var exit *exec.ExitError
		if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || failure.ContextErr != context.Canceled || failure.Error() != "PLATFORM_COMMAND_CANCELLED" || !errors.As(err, &exit) {
			t.Fatal("cancellation lost its context or process cause")
		}
		if runtime.GOOS != "windows" && (failure.Signal != syscall.SIGKILL || failure.ExitCode != -1) {
			t.Fatal("canceled process has incorrect kernel status")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled fixture did not finish")
	}
}

func TestCommandBudgetPreservesDeadlineAndActualProcessExit(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	command := commandFixture(t, "wait", ready)
	command.Timeout = 2 * time.Second
	_, err := Run(context.Background(), command)
	failure := commandFailure(t, err)
	var exit *exec.ExitError
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || failure.ContextErr != context.DeadlineExceeded || failure.Error() != "PLATFORM_COMMAND_DEADLINE_EXCEEDED" || !errors.As(err, &exit) {
		t.Fatal("budget exhaustion lost its context or process cause")
	}
	if raw, err := os.ReadFile(ready); err != nil || string(raw) != "ready" {
		t.Fatal("budget fixture never reached its bounded wait")
	}
	if runtime.GOOS != "windows" && (failure.Signal != syscall.SIGKILL || failure.ExitCode != -1) {
		t.Fatal("timed-out process has incorrect kernel status")
	}
}

func TestCommandStartFailurePreservesCauseWithoutExposingToolPath(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "private-tool-path")
	_, err := Run(context.Background(), Command{Tool: tool})
	failure := commandFailure(t, err)
	var path *os.PathError
	if failure.ExitCode != -1 || failure.Signal != nil || failure.ContextErr != nil || !errors.As(err, &path) || !errors.Is(err, os.ErrNotExist) || err.Error() != "PLATFORM_COMMAND_FAILED" || strings.Contains(err.Error(), tool) {
		t.Fatal("start failure lost its cause or exposed tool path")
	}
}

func TestCommandSuccessKeepsExactStdout(t *testing.T) {
	out, err := Run(context.Background(), commandFixture(t, "success"))
	if err != nil || string(out) != "exact successful output\n" {
		t.Fatal("successful stdout contract changed")
	}
}

func TestCommandOutputBudgetsNeverPublishTruncatedSuccess(t *testing.T) {
	for _, limit := range []int{0, 1024, 6 << 20} {
		budget := limit
		if budget == 0 {
			budget = 4 << 20
		}
		for _, extra := range []int{0, 1} {
			command := commandFixture(t, "output", strconv.Itoa(budget+extra))
			command.OutputLimit = limit
			out, err := Run(context.Background(), command)
			if extra == 0 {
				if err != nil || len(out) != budget || string(out) != strings.Repeat("x", budget) {
					t.Fatal("complete output at budget was lost", limit, len(out), err)
				}
			} else {
				failure := commandFailure(t, err)
				if out != nil || failure.ExitCode != 0 || !errors.Is(err, ErrCommandOutputLimit) || err.Error() != "PLATFORM_COMMAND_OUTPUT_LIMIT_EXCEEDED" {
					t.Fatal("truncated successful process became a complete inventory", limit, len(out), err)
				}
			}
		}
	}
	for _, limit := range []int{-1, (32 << 20) + 1} {
		out, err := Run(context.Background(), Command{Tool: "not-executed", OutputLimit: limit})
		if out != nil || err == nil || err.Error() != "PLATFORM_COMMAND_OUTPUT_LIMIT_INVALID" {
			t.Fatal("unbounded or invalid output budget admitted", limit)
		}
	}
}

func TestCommandFailureRetainsBoundedPlatformDiagnostics(t *testing.T) {
	command := commandFixture(t, "exit", "argument-value")
	command.Stdin = []byte("input-value")
	_, err := Run(context.Background(), command)
	failure := commandFailure(t, err)
	if !failure.OutputComplete || string(failure.Stdout) != "stdout-secret input-value argument-value" || string(failure.Stderr) != "stderr-secret input-value argument-value" {
		t.Fatal("complete system refusal diagnostics were lost")
	}
	_, err = Run(context.Background(), commandFixture(t, "diagnostic-overflow"))
	failure = commandFailure(t, err)
	if failure.ExitCode != 7 || failure.OutputComplete || len(failure.Stderr) != 64<<10 || strings.Contains(failure.Error(), "xxx") {
		t.Fatal("truncated diagnostics became a complete receipt or escaped the public error")
	}
}
