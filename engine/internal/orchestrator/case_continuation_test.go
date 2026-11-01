package orchestrator

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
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

func TestUnclosedInterruptedProducerDoesNotDispatchNextCase(t *testing.T) {
	o, _, run := nativeReportRun(t, nativeRunOptions{interruptTap: true, blockedClose: true, nextCase: true})
	if len(run.AttemptIDs) != 1 || run.Verdict.Headline == "pass" {
		t.Fatal("unsettled native input admitted a successor", run)
	}
	var first contracts.Attempt
	if _, err := o.Store.Get(context.Background(), "attempt", run.AttemptIDs[0], &first); err != nil || first.Lifecycle != "interrupted" {
		t.Fatal(first, err)
	}
}

func TestInterruptedCaseContinuesOnlyAfterOriginalProducerClosedAndNewSessionPublished(t *testing.T) {
	for _, retry := range []bool{false, true} {
		name := "no-retry"
		if retry {
			name = "retry-current-case"
		}
		t.Run(name, func(t *testing.T) {
			o, provider, run := nativeReportRun(t, nativeRunOptions{interruptTap: true, threeCases: true, recoverTap: retry})
			ctx := context.Background()
			wantTests := []string{"before", "interrupted", "after"}
			if retry {
				wantTests = []string{"before", "interrupted", "interrupted", "after"}
			}
			var attempts []contracts.Attempt
			var tests []string
			for _, id := range run.AttemptIDs {
				var attempt contracts.Attempt
				if _, err := o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
					t.Fatal(err)
				}
				attempts = append(attempts, attempt)
				tests = append(tests, attempt.TestID)
			}
			if !reflect.DeepEqual(tests, wantTests) {
				t.Fatal("independent case was skipped or retry policy changed", tests, run)
			}
			first, interrupted, next := attempts[0], attempts[1], attempts[2]
			if interrupted.Lifecycle != "interrupted" || interrupted.Verdict.Headline != "undetermined" ||
				first.Verdict.Headline != "pass" || attempts[len(attempts)-1].Verdict.Headline != "pass" ||
				next.SessionIDAtStart == interrupted.SessionIDAtStart || next.HoldID != interrupted.HoldID || next.EpochAtStart != interrupted.EpochAtStart {
				t.Fatal("original failure or next generation/owner was lost", attempts)
			}
			if retry {
				if next.PreviousAttemptID != interrupted.AttemptID || next.RetryReason != "connection" || !contains(run.Verdict.Flags, "recovered_after_interruption") {
					t.Fatal("retry provenance missing", next, run.Verdict)
				}
			} else if next.PreviousAttemptID != "" || next.RetryReason != "" || next.Index != 0 || run.Verdict.Headline != "undetermined" {
				t.Fatal("independent case became a retry or concealed the interruption", next, run.Verdict)
			}
			input := interrupted.Inputs[len(interrupted.Inputs)-1]
			var original contracts.NativeInput
			if _, err := o.Store.Get(ctx, "input", input.InputID, &original); err != nil || original.Operation != "tap" ||
				original.Settlement != "interrupted" || !reflect.DeepEqual(input, original) {
				t.Fatal("reset rewrote the old input", input, original, err)
			}
			provider.mu.Lock()
			count := 0
			for _, command := range provider.commands {
				if command.RequestID == original.InputID {
					count++
				}
			}
			lifecycle := append([]string(nil), provider.lifecycle...)
			provider.mu.Unlock()
			if count != 1 || len(lifecycle) != 3 || !strings.HasPrefix(lifecycle[0], "prepare:") || lifecycle[1] != "close:"+strings.TrimPrefix(lifecycle[0], "prepare:") || !strings.HasPrefix(lifecycle[2], "prepare:") {
				t.Fatal("old request replayed or original executor was not closed before replacement", count, lifecycle)
			}
			oldID := strings.TrimPrefix(lifecycle[0], "prepare:")
			var old contracts.PreparationRecord
			if _, err := o.Store.Get(ctx, "preparation", oldID, &old); err != nil || old.State != "resources_closed" || len(old.Resources) != 1 || old.Resources[0].Status != "closed" || old.Resources[0].ProofRef == "" {
				t.Fatal("old native producer lacks durable retirement proof", old, err)
			}
			var sessionClosed contracts.ResourceClosure
			rows, err := o.Store.List(ctx, "closure", "w")
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range rows {
				var resource contracts.ResourceClosure
				if err := json.Unmarshal(raw, &resource); err != nil {
					t.Fatal(err)
				}
				if resource.Kind == "native_session" && resource.ProofRef == "native-session-stopped:"+interrupted.SessionIDAtStart {
					sessionClosed = resource
				}
			}
			if sessionClosed.Status != "closed" || sessionClosed.DeviceID != interrupted.DeviceID {
				t.Fatal("fresh session admitted without old session closure", sessionClosed)
			}
			last := attempts[len(attempts)-1]
			if last.PreviousAttemptID != "" || last.RetryReason != "" || last.Index != 0 {
				t.Fatal("last independent case inherited retry state", last)
			}
		})
	}
}

func TestUnclosedInterruptedProducerStopsOnlyItsDeviceLane(t *testing.T) {
	o, provider, run := nativeReportRun(t, nativeRunOptions{interruptTap: true, threeCases: true, twoDevices: true, blockedClose: true})
	ctx := context.Background()
	byDevice := map[string][]string{}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
			t.Fatal(err)
		}
		byDevice[attempt.DeviceID] = append(byDevice[attempt.DeviceID], attempt.TestID)
		if attempt.DeviceID == "fake-device-1" && attempt.TestID == "interrupted" && attempt.Lifecycle != "interrupted" {
			t.Fatal("original interruption disappeared", attempt)
		}
		if attempt.DeviceID == "fake-device-2" && attempt.Verdict.Headline != "pass" {
			t.Fatal("unrelated device did not complete", attempt)
		}
	}
	if !reflect.DeepEqual(byDevice["fake-device-1"], []string{"before", "interrupted"}) || !reflect.DeepEqual(byDevice["fake-device-2"], []string{"before", "interrupted", "after"}) {
		t.Fatal("unclosed producer leaked into next case or stopped another lane", byDevice)
	}
	blocked, err := o.Authority.Device(ctx, "fake-device-1")
	if err != nil || !blocked.Fenced || blocked.HoldID == "" {
		t.Fatal("uncertain original owner was released", blocked, err)
	}
	other, err := o.Authority.Device(ctx, "fake-device-2")
	if err != nil || other.Fenced || other.HoldID != "" {
		t.Fatal("neighbour did not release", other, err)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	ids := map[string]bool{}
	for _, command := range provider.commands {
		if ids[command.RequestID] {
			t.Fatal("request replayed", command)
		}
		ids[command.RequestID] = true
	}
}
