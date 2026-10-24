package appsource

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"errors"
	"testing"
)

func TestRecordedStrictCommandKeepsOriginalSuccessfulExitAndDiagnostics(t *testing.T) {
	journal := Journal{Commands: []CommandResult{}}
	recorder := &recorder{dir: t.TempDir(), journal: &journal}
	_, err := recorder.Run(context.Background(), providers.Command{Tool: "/bin/sh", Args: []string{"-c", "printf original-stdout; printf original-stderr >&2"}, RequireEmptyStderr: true})
	var result *providers.CommandError
	if !errors.As(err, &result) || result.ExitCode != 0 || !result.OutputComplete || string(result.Stdout) != "original-stdout" || string(result.Stderr) != "original-stderr" {
		t.Fatal(result, err)
	}
	if len(journal.Commands) != 1 || journal.Commands[0].ExitCode != 0 || !journal.Commands[0].ChildrenClosed || journal.Commands[0].ErrorCode == "" {
		t.Fatal("original completion was lost or accepted as clean", journal.Commands)
	}
}
