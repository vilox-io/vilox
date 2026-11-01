package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"testing"
	"time"
)

func TestWeakerEvidenceCannotSatisfyFrozenObligation(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Lifecycle: "completed", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "target", Source: "network", SourceStrength: "target-app", Required: true, Status: "not_run"}}}
	if err = s.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: s, Authority: authority.New(s, ev, nil), Evidence: ev}
	c, err := o.recordCheck(ctx, contracts.Workspace{WorkspaceID: "w"}, a, "target", "network", "route-only", "pass", []string{"flow"}, "")
	if err != nil || c.Status != "unverified" {
		t.Fatal(c, err)
	}
	if _, err = s.Get(ctx, "attempt", "a", &a); err != nil {
		t.Fatal(err)
	}
	if v := Verdict(a); v.ExitCode != 2 {
		t.Fatal("weaker source produced a green result", v)
	}
}

func TestAttemptSealWaitsForAdmittedHostOperationsAndRejectsNewOnes(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := &Orchestrator{Store: db}
	leave, err := o.enterAttemptOp("a")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- o.closeAttemptOps("a") }()
	ops := o.operations("a")
	for {
		ops.mu.Lock()
		closing := ops.closing
		ops.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := o.enterAttemptOp("a"); err == nil {
		t.Fatal("operation admitted after close barrier")
	}
	select {
	case <-done:
		t.Fatal("sealed with an active operation")
	default:
	}
	leave()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCaseDraftCannotOverwriteAnotherWorkspace(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	o := &Orchestrator{Store: s}
	ctx := context.Background()
	draft, err := o.SaveDraft(ctx, "one", "", "original", "import { test } from '@vilox/test'; test('Example', async () => {});", "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := draft["caseId"].(string)
	if _, err = o.SaveDraft(ctx, "two", id, "replacement", "import { test } from '@vilox/test'; test('Example', async () => {});", "typescript", nil, draftRevision(t, o, "one", id)); err == nil {
		t.Fatal("foreign draft overwritten")
	}
	var saved struct{ Title string }
	if _, err = s.Get(ctx, "case_draft", id, &saved); err != nil || saved.Title != "original" {
		t.Fatal(saved, err)
	}

}
