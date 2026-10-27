package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestFailedCaseContinuesDeviceQueueAndPreservesFailure(t *testing.T) {
	for _, mode := range []string{"observation", "native", "timeout", "assertion", "fixture"} {
		t.Run(mode, func(t *testing.T) {
			o, provider, run := nativeReportRun(t, nativeRunOptions{firstFailure: mode, nextCase: true})
			if len(run.AttemptIDs) != 2 || run.Verdict.Headline == "pass" {
				t.Fatalf("failed case stopped the queue or was hidden: %+v", run)
			}
			attempts := make([]contracts.Attempt, 2)
			for i, id := range run.AttemptIDs {
				if _, err := o.Store.Get(context.Background(), "attempt", id, &attempts[i]); err != nil {
					t.Fatal(err)
				}
			}
			first, next := attempts[0], attempts[1]
			if first.TestID != "login" || first.SealedAt == "" || first.Verdict.Headline == "pass" ||
				next.TestID != "next" || next.Lifecycle != "completed" || next.Verdict.Headline != "pass" ||
				next.PreviousAttemptID != "" || next.RetryReason != "" {
				t.Fatal("next case was not independent of the retained failure", attempts)
			}
			if mode == "observation" && (first.Lifecycle != "author_error" || len(first.AuthorFailures) != 1 || first.AuthorFailures[0].Code != "OBSERVATION_CAPTURE_CHANGED") {
				t.Fatal("original observation error changed", first)
			}
			if mode == "native" && (len(first.Inputs) == 0 || first.Inputs[len(first.Inputs)-1].Settlement != "settled_error") {
				t.Fatal("known native failure lost its receipt", first)
			}
			if mode == "timeout" && first.Lifecycle != "timed_out" {
				t.Fatal("worker timeout did not retain its lifecycle", first)
			}
			if mode == "assertion" && first.Verdict.Headline != "fail" {
				t.Fatal("assertion failure changed", first)
			}
			if mode == "fixture" {
				found := false
				for _, resource := range first.Cleanup {
					if resource.Kind == "fixture" && resource.Status == "unresolved" && resource.RequiredForVerdict && !resource.Critical {
						found = true
					}
				}
				if !found {
					t.Fatal("fixture failure was hidden to advance the queue", first)
				}
			}
			provider.mu.Lock()
			defer provider.mu.Unlock()
			for _, input := range next.Inputs {
				if input.Operation == "launch" && input.Settlement == "settled_ok" {
					for _, command := range provider.commands {
						if command.RequestID == input.InputID {
							return
						}
					}
				}
			}
			t.Fatal("next author did not actually dispatch to the native provider", next.Inputs)
		})
	}
}

func TestInterruptedInputDoesNotDispatchNextCase(t *testing.T) {
	o, _, run := nativeReportRun(t, nativeRunOptions{interruptTap: true, nextCase: true})
	if len(run.AttemptIDs) != 1 || run.Verdict.Headline == "pass" {
		t.Fatal("unsettled native input admitted a successor", run)
	}
	var first contracts.Attempt
	if _, err := o.Store.Get(context.Background(), "attempt", run.AttemptIDs[0], &first); err != nil || first.Lifecycle != "interrupted" {
		t.Fatal(first, err)
	}
}
