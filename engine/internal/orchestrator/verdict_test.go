package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func cleanAttempt() contracts.Attempt {
	return contracts.Attempt{Lifecycle: "completed", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "business", Required: true, Source: "ui", Method: "deterministic", Status: "pass", EvidenceRefs: []string{"ev_1"}}}, Inputs: []contracts.NativeInput{}, Cleanup: []contracts.ResourceClosure{}}
}
func TestVerdictTruthTable(t *testing.T) {
	cases := []struct {
		name, want string
		code       int64
		change     func(*contracts.Attempt)
	}{
		{"clean", "pass", 0, func(*contracts.Attempt) {}}, {"no checks", "undetermined", 2, func(a *contracts.Attempt) { a.Checks = nil }},
		{"only value", "undetermined", 2, func(a *contracts.Attempt) { a.Checks[0].Source = "value" }}, {"only model", "undetermined", 2, func(a *contracts.Attempt) { a.Checks[0].Method = "model_review" }},
		{"required fail", "fail", 1, func(a *contracts.Attempt) { a.Checks[0].Status = "fail" }}, {"optional fail", "pass", 0, func(a *contracts.Attempt) {
			a.Checks = append(a.Checks, contracts.CheckResult{Required: false, Status: "fail"})
		}},
		{"unknown", "undetermined", 2, func(a *contracts.Attempt) {
			a.Inputs = []contracts.NativeInput{{Settlement: "unknown_maybe_dispatched"}}
		}},
		{"fail before unknown", "fail", 1, func(a *contracts.Attempt) {
			a.Checks[0].Status = "fail"
			a.Inputs = []contracts.NativeInput{{Settlement: "unknown_in_flight"}}
		}},
		{"fail after unknown", "undetermined", 2, func(a *contracts.Attempt) { a.Checks[0].Status = "fail"; a.Checks[0].AfterUnknownInput = true }},
		{"cancel", "incomplete", 3, func(a *contracts.Attempt) { a.Lifecycle = "cancelled"; a.Checks[0].Status = "not_run" }},
		{"cancel prior fail", "fail", 1, func(a *contracts.Attempt) { a.Lifecycle = "cancelled"; a.Checks[0].Status = "fail" }},
		{"cancel unknown", "undetermined", 2, func(a *contracts.Attempt) {
			a.Lifecycle = "cancelled"
			a.Inputs = []contracts.NativeInput{{Settlement: "unknown_in_flight"}}
		}},
		{"all skip", "incomplete", 3, func(a *contracts.Attempt) { a.Checks[0].Status = "skip" }},
		{"missing evidence", "undetermined", 2, func(a *contracts.Attempt) { a.EvidenceComplete = false }},
		{"critical closure failed", "undetermined", 2, func(a *contracts.Attempt) {
			a.Cleanup = []contracts.ResourceClosure{{Critical: true, Status: "failed"}}
		}},
		{"required closure failed", "undetermined", 2, func(a *contracts.Attempt) {
			a.Cleanup = []contracts.ResourceClosure{{RequiredForVerdict: true, Status: "failed"}}
		}},
		{"optional cache failure", "pass", 0, func(a *contracts.Attempt) { a.Cleanup = []contracts.ResourceClosure{{Status: "failed"}} }},
		{"superseded without proof", "undetermined", 2, func(a *contracts.Attempt) {
			a.Cleanup = []contracts.ResourceClosure{{Critical: true, Status: "superseded"}}
		}},
		{"superseded with proof", "pass", 0, func(a *contracts.Attempt) {
			a.Cleanup = []contracts.ResourceClosure{{Critical: true, Status: "superseded", ProofRef: "specific-fence-resource"}}
		}},
		{"definition mismatch", "incomplete", 3, func(a *contracts.Attempt) { a.Lifecycle = "definition_mismatch" }},
		{"prepare failed", "incomplete", 3, func(a *contracts.Attempt) { a.Lifecycle = "prepare_failed" }},
		{"unverified", "undetermined", 2, func(a *contracts.Attempt) { a.Checks[0].Status = "unverified" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := cleanAttempt()
			c.change(&a)
			got := Verdict(a)
			if got.Headline != c.want || got.ExitCode != c.code {
				t.Fatalf("got %+v want %s/%d", got, c.want, c.code)
			}
		})
	}
}
func TestRetryAndAggregate(t *testing.T) {
	bad, good := cleanAttempt(), cleanAttempt()
	bad.Checks[0].Status = "fail"
	bad.Verdict = Verdict(bad)
	good.Verdict = Verdict(good)
	for _, allow := range []bool{false, true} {
		got := FoldRetry([]contracts.Attempt{bad, good}, allow)
		want := int64(4)
		if allow {
			want = 0
		}
		if got.Headline != "flaky" || got.ExitCode != want {
			t.Fatal(got)
		}
	}
	if got := Aggregate([]contracts.Verdict{{Headline: "flaky", ExitCode: 4}, {Headline: "undetermined", ExitCode: 2}, {Headline: "incomplete", ExitCode: 3}}); got.Headline != "undetermined" {
		t.Fatal(got)
	}
	if got := FoldRetry([]contracts.Attempt{bad}, false); got.Headline != "fail" {
		t.Fatal(got)
	}
}
