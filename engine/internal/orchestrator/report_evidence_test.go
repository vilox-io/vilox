package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"os"
	"path/filepath"
	"testing"
)

func TestSealingMissingRequiredEvidenceRecordsGapAndRetainsOriginalAttempt(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	item, err := ev.Put(ctx, "w", "tree", []byte(`{"observed":true}`), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(db.Root, "objects", item.Hash[:2], item.Hash)); err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", TestID: "t", DeviceID: "device", Lifecycle: "completed", SealedAt: store.Now(), EvidenceComplete: true, Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0}, Checks: []contracts.CheckResult{{ObligationID: "visible", Required: true, Source: "ui", Method: "deterministic", Status: "pass", EvidenceRefs: []string{item.EvidenceID}}}}
	run := contracts.Run{RunID: "r", WorkspaceID: "w", DeviceIDs: []string{"device"}, AttemptIDs: []string{"a"}, Lifecycle: "finished", SealedAt: store.Now(), Verdict: attempt.Verdict}
	if err = db.Put(ctx, "attempt", "a", "w", attempt); err != nil {
		t.Fatal(err)
	}
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "t"}}}, map[string]string{"device": "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Batch(ctx, []store.Doc{{Kind: "run_plan", ID: run.RunID, Workspace: "w", Value: plan}, {Kind: "run_native_scope", ID: run.RunID, Workspace: "w", Value: emptyNativeScope(run)}, {Kind: "device", ID: "device", Value: contracts.Device{DeviceID: "device", Platform: "fake"}}}, "fixture.plan", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: db, Evidence: ev, Privacy: priv, Authority: authority.New(db, ev, priv, nil)}
	if err = o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Get(ctx, "run", "r", &run); err != nil || run.Verdict.Headline != "undetermined" {
		t.Fatal(run, err)
	}
	var original contracts.Attempt
	if _, err = db.Get(ctx, "attempt", "a", &original); err != nil || original.Verdict.Headline != "pass" || original.SealedAt != attempt.SealedAt {
		t.Fatal("sealed attempt history was rewritten", original, err)
	}
	report, err := o.Report(ctx, "w", "r")
	if err != nil {
		t.Fatal(err)
	}
	issues, ok := report["evidenceIssues"].([]any)
	if !ok || len(issues) != 1 {
		t.Fatal("missing evidence was silently omitted", report["evidenceIssues"])
	}
}
