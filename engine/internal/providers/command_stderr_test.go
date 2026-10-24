package providers

import (
	"context"
	"errors"
	"testing"
)

func TestStrictCommandRetainsDiagnosticsEvenWithSuccessfulExit(t *testing.T) {
	command := Command{Tool: "/bin/sh", Args: []string{"-c", "printf original-stdout; printf original-stderr >&2"}, RequireEmptyStderr: true}
	_, err := Run(context.Background(), command)
	var result *CommandError
	if !errors.As(err, &result) || result.ExitCode != 0 || !result.OutputComplete || string(result.Stdout) != "original-stdout" || string(result.Stderr) != "original-stderr" {
		t.Fatal("successful exit discarded diagnostics", result, err)
	}
	command.RequireEmptyStderr = false
	stdout, err := Run(context.Background(), command)
	if err != nil || string(stdout) != "original-stdout" {
		t.Fatal("ordinary command behavior changed", string(stdout), err)
	}
}

func TestCommandOutputOverflowPreservesBoundedOriginalDiagnostics(t *testing.T) {
	_, err := Run(context.Background(), Command{Tool: "/bin/sh", Args: []string{"-c", "printf 123456789; printf diagnostic >&2"}, OutputLimit: 4, RequireEmptyStderr: true})
	var result *CommandError
	if !errors.As(err, &result) || !errors.Is(err, ErrCommandOutputLimit) || result.ExitCode != 0 || result.OutputComplete || string(result.Stdout) != "1234" || string(result.Stderr) != "diagnostic" {
		t.Fatal("overflow lost bounded original bytes or became complete", result, err)
	}
}
