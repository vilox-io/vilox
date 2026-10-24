package orchestrator

import (
	"context"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

// Actual Node worker processes use the Engine's author operation port. Only the
// native SDK is a fixture: this proves orchestration, not hardware acceptance.
func TestInterruptedCaseRestartsAtItsBaselineWithANewAttemptAndSession(t *testing.T) {
	for _, recover := range []bool{false, true} {
		name := "recovery-disabled"
		if recover {
			name = "recovery-enabled"
		}
		t.Run(name, func(t *testing.T) {
			o, provider, run := nativeReportRun(t, nativeRunOptions{interruptTap: true, recoverTap: recover})
			wantAttempts, headline := 1, "undetermined"
			wantOperations := []string{"install", "reset", "launch", "tap"}
			if recover {
				wantAttempts, headline = 2, "pass"
				wantOperations = append(wantOperations, "reset", "launch", "tap")
			}
			if len(run.AttemptIDs) != wantAttempts || run.Verdict.Headline != headline {
				for _, id := range run.AttemptIDs {
					var attempt contracts.Attempt
					_, _ = o.Store.Get(context.Background(), "attempt", id, &attempt)
					t.Logf("attempt=%+v", attempt)
				}
				t.Fatal(run)
			}
			var first contracts.Attempt
			if _, err := o.Store.Get(context.Background(), "attempt", run.AttemptIDs[0], &first); err != nil {
				t.Fatal(err)
			}
			if first.Lifecycle != "interrupted" || first.Verdict.Headline != "undetermined" || first.BaselineInputID == "" {
				t.Fatal(first)
			}
			lastInput := first.Inputs[len(first.Inputs)-1]
			if lastInput.Operation != "tap" || lastInput.Settlement != "interrupted" {
				t.Fatal("original interrupted step was rewritten", first.Inputs)
			}
			provider.mu.Lock()
			operations := make([]string, len(provider.commands))
			ids := map[string]bool{}
			for index, command := range provider.commands {
				operations[index] = command.Operation
				if ids[command.RequestID] {
					t.Error("a native request was replayed", command.RequestID)
				}
				ids[command.RequestID] = true
			}
			provider.mu.Unlock()
			if !reflect.DeepEqual(operations, wantOperations) {
				t.Fatal("case resumed at an old step or repeated a reset", operations)
			}
			if recover {
				if !contains(run.Verdict.Flags, "recovered_after_interruption") {
					t.Fatal("report concealed the recovered interruption", run.Verdict)
				}
				var second contracts.Attempt
				if _, err := o.Store.Get(context.Background(), "attempt", run.AttemptIDs[1], &second); err != nil {
					t.Fatal(err)
				}
				if second.PreviousAttemptID != first.AttemptID || second.RetryReason != "connection" ||
					second.SessionIDAtStart == first.SessionIDAtStart || second.BaselineInputID == first.BaselineInputID || second.Verdict.Headline != "pass" {
					t.Fatal("new attempt did not own a fresh session and baseline", first, second)
				}
			}
			d, err := o.Authority.Device(context.Background(), "fake-device")
			if err != nil || d.HoldID != "" || d.Fenced {
				t.Fatal("finished device remained occupied", d, err)
			}
		})
	}
}
