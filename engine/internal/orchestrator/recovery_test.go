package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
	"testing"
)

func TestHostRecoveryRetainsValidFailureAndSealsOutstandingAttempt(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	a := authority.New(s, ev, priv, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	auth := authz.New(s, keys)
	o := New(s, a, auth, ev, nil, nil, priv)
	h, err := a.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", TestID: "t", DeviceID: h.DeviceID, HoldID: h.HoldID, EpochAtStart: h.Epoch, Lifecycle: "running", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "before-crash", Required: true, Status: "fail", Source: "ui", Method: "deterministic"}}}
	input := contracts.NativeInput{InputID: "i", OwnerID: "r", DeviceID: h.DeviceID, AttemptID: "a", Epoch: h.Epoch, StudioState: "dispatching", Settlement: "unknown_maybe_dispatched"}
	run := contracts.Run{RunID: "r", WorkspaceID: "w", Lifecycle: "running", AttemptIDs: []string{"a"}, DeviceIDs: []string{h.DeviceID}}
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "t"}}}, map[string]contracts.Device{h.DeviceID: {Platform: "android", Kind: "unknown"}})
	if err != nil {
		t.Fatal(err)
	}
	scope := emptyNativeScope(run)
	scope.Holds = append(scope.Holds, RunNativeHold{HoldID: h.HoldID, DeviceID: h.DeviceID, Epoch: h.Epoch})
	if err = s.Batch(ctx, []store.Doc{{Kind: "attempt", ID: "a", Workspace: "w", Value: attempt}, {Kind: "input", ID: "i", Workspace: "w", Value: input}, {Kind: "run", ID: "r", Workspace: "w", Value: run}, {Kind: "run_plan", ID: "r", Workspace: "w", Value: plan}, {Kind: "run_native_scope", ID: "r", Workspace: "w", Value: scope}}, "fixture", "r", nil); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Attempt(ctx, "a", "w")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = o.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(ctx, "attempt", "a", &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.SealedAt == "" || attempt.Lifecycle != "host_interrupted" || attempt.Verdict.ExitCode != 1 || len(attempt.Inputs) != 1 {
		t.Fatal(attempt)
	}
	if _, err = s.Get(ctx, "run", "r", &run); err != nil || run.Verdict.ExitCode != 1 || run.SealedAt == "" {
		t.Fatal(run, err)
	}
	if _, err = o.Report(ctx, "w", "r"); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Authenticate(ctx, "Bearer "+token); err == nil {
		t.Fatal("old worker retained authority")
	}
	if err = o.Recover(ctx); err != nil {
		t.Fatal("sealed history recovery was not idempotent", err)
	}
}
