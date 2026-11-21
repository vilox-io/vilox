package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
	"reflect"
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
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	a := authority.New(s, ev, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	auth := authz.New(s)
	o := New(s, a, auth, ev, nil, nil)
	h, err := a.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", TestID: "t", DeviceID: h.DeviceID, HoldID: h.HoldID, EpochAtStart: h.Epoch, SessionIDAtStart: h.SessionID, Lifecycle: "running", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "before-crash", Required: true, Status: "fail", Source: "ui", Method: "deterministic"}}}
	input := contracts.NativeInput{InputID: "i", OwnerID: "r", DeviceID: h.DeviceID, AttemptID: "a", HoldID: h.HoldID, SessionID: h.SessionID, Epoch: h.Epoch, StudioState: "dispatching", Settlement: "running"}
	run := contracts.Run{RunID: "r", WorkspaceID: "w", Lifecycle: "running", AttemptIDs: []string{"a"}, DeviceIDs: []string{h.DeviceID}}
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{h.DeviceID: {Platform: "android", Kind: "unknown"}})
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "t"}}})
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

func TestRecoveryRetiresSealedLocalSourcesWithoutChangingUnknownRemoteEffects(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := authz.New(db)
	o := &Orchestrator{Store: db, Auth: auth}
	run := contracts.Run{RunID: "sealed", WorkspaceID: "w", SealedAt: "original-seal", AttemptIDs: []string{"old-attempt"}, Verdict: contracts.Verdict{Headline: "undetermined", ExitCode: 2}}
	remote := contracts.ResourceClosure{ResourceID: "remote", Kind: "backend_effect", OwnerScope: "attempt", OwnerID: "old-attempt", Critical: true, Status: "unresolved", Reason: "original remote outcome unknown"}
	local := contracts.ResourceClosure{ResourceID: "local", Kind: "attempt_operations", OwnerScope: "attempt", OwnerID: "old-attempt", Critical: true, Status: "unresolved"}
	result := contracts.ResourceClosure{ResourceID: "result", Kind: "backend_result", OwnerScope: "attempt", OwnerID: "old-attempt", Status: "pending"}
	if err := db.Batch(ctx, []store.Doc{
		{Kind: "run", ID: run.RunID, Workspace: "w", Value: run},
		{Kind: "attempt", ID: "old-attempt", Workspace: "w", Value: contracts.Attempt{AttemptID: "old-attempt", RunID: run.RunID, SealedAt: run.SealedAt}},
		{Kind: "report", ID: run.RunID, Workspace: "w", Value: map[string]string{"verdict": "original-undetermined"}},
		{Kind: "closure", ID: remote.ResourceID, Workspace: "w", Value: remote},
		{Kind: "closure", ID: local.ResourceID, Workspace: "w", Value: local},
		{Kind: "closure", ID: result.ResourceID, Workspace: "w", Value: result},
	}, "fixture", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Attempt(ctx, "old-attempt", "w")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Authenticate(ctx, "Bearer "+token); err == nil {
		t.Fatal("a sealed run retained its old author credential")
	}
	var current contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", "local", &current); err != nil || current.Status != "closed" || current.ProofRef == "" {
		t.Fatal("sealed run's local producer was skipped", current, err)
	}
	current = contracts.ResourceClosure{}
	if _, err := db.Get(ctx, "closure", "remote", &current); err != nil || !reflect.DeepEqual(current, remote) {
		t.Fatal("local recovery changed an uncertain remote effect", current, err)
	}
	var retained contracts.Run
	if _, err := db.Get(ctx, "run", run.RunID, &retained); err != nil || !reflect.DeepEqual(retained, run) {
		t.Fatal("recovery rewrote a sealed historical verdict", retained, err)
	}
	before, err := db.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if after, err := db.Seq(ctx); err != nil || after != before {
		t.Fatal("unchanged remote obligations were republished on every startup", before, after, err)
	}
}
