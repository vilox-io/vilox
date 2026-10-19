package workersup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSuccessfulExitStillRequiresMatchingCompletedOutcome(t *testing.T) {
	expected := ManifestTest{TestID: "test", Hash: "frozen"}
	valid := func() map[string]any {
		return map[string]any{"testId": "test", "hash": "frozen", "status": "completed", "error": "", "fenced": false}
	}
	if err := validateAttemptOutcome(valid(), expected); err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]any{{"testId": "foreign"}, {"hash": "other-version"}, {"status": "error"}, {"error": "AUTHOR_EXECUTION_ERROR"}, {"fenced": true}, {"fenced": "false"}} {
		result := valid()
		for key, value := range change {
			result[key] = value
		}
		if err := validateAttemptOutcome(result, expected); err == nil {
			t.Fatal("invalid outcome accepted", change)
		}
	}
}

func TestWorkerBudgetTimeoutHasItsOwnOutcome(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	script := filepath.Join(t.TempDir(), "blocked.mjs")
	if err = os.WriteFile(script, []byte("await new Promise(() => { setInterval(() => {}, 1000); });\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := Supervisor{Node: node, Bootstrap: script}
	if _, err = s.execute(context.Background(), nil, nil, 25*time.Millisecond); !errors.Is(err, ErrWorkerTimedOut) {
		t.Fatal("timeout misclassified as author failure", err)
	}
}
