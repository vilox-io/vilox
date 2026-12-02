package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func openClosureTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func testClosure(id, owner string) contracts.ResourceClosure {
	return contracts.ResourceClosure{
		ResourceID: id, Kind: "worker_process", OwnerScope: "run", OwnerID: owner,
		Critical: true, Status: "pending",
	}
}

func TestClosureMemoryPutGetAndRevision(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, id = "workspace_test", "closure_resource"

	if err := db.Put(ctx, "closure", id, workspace, testClosure(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	var current contracts.ResourceClosure
	if revision, err := db.Get(ctx, "closure", id, &current); err != nil || revision != 1 {
		t.Fatalf("get revision = %d, err = %v", revision, err)
	}
	if current.ResourceID != id || current.OwnerID != "run_owner" || current.Status != "pending" {
		t.Fatalf("closure = %#v", current)
	}
	if revision, err := db.GetInWorkspace(ctx, "closure", id, workspace, &current); err != nil || revision != 1 {
		t.Fatalf("workspace get revision = %d, err = %v", revision, err)
	}
	if _, err := db.GetInWorkspace(ctx, "closure", id, "workspace_other", &current); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace get = %v, want ErrNotFound", err)
	}
	if _, err := db.GetScoped(ctx, "closure", id, workspace, &current); err != nil {
		t.Fatalf("scoped get: %v", err)
	}

	updated := testClosure(id, "run_owner")
	updated.Status = "closed"
	if err := db.Put(ctx, "closure", id, workspace, updated); err != nil {
		t.Fatal(err)
	}
	if revision, err := db.Get(ctx, "closure", id, &current); err != nil || revision != 2 {
		t.Fatalf("updated revision = %d, err = %v", revision, err)
	}
	if current.Status != "closed" {
		t.Fatalf("updated closure = %#v", current)
	}
}

func TestClosureCreateOnlyAndExpectedConflicts(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, id = "workspace_test", "closure_resource"

	if err := db.Put(ctx, "closure", id, workspace, testClosure(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	if err := db.Batch(ctx, []Doc{{Kind: "closure", ID: id, Workspace: workspace, Value: testClosure(id, "run_owner"), CreateOnly: true}}, "", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create = %v, want ErrConflict", err)
	}
	wrong := int64(7)
	if err := db.Batch(ctx, []Doc{{Kind: "closure", ID: id, Workspace: workspace, Value: testClosure(id, "run_owner"), Expected: &wrong}}, "", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong expected = %v, want ErrConflict", err)
	}
	revision := int64(1)
	updated := testClosure(id, "run_owner")
	updated.Status = "superseded"
	if err := db.Batch(ctx, []Doc{{Kind: "closure", ID: id, Workspace: workspace, Value: updated, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatalf("expected update: %v", err)
	}
	var current contracts.ResourceClosure
	if got, err := db.Get(ctx, "closure", id, &current); err != nil || got != 2 || current.Status != "superseded" {
		t.Fatalf("expected update result revision=%d closure=%#v err=%v", got, current, err)
	}
}

func TestClosureReadOnlyCheckRunsAndRejects(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, id = "workspace_test", "closure_resource"

	if err := db.Put(ctx, "closure", id, workspace, testClosure(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	called := false
	err := db.Batch(ctx, []Doc{{Kind: "closure", ID: id, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
		called = true
		return errors.New("closure rejected")
	}}}, "", "", nil)
	if !called {
		t.Fatal("read-only closure check was not called")
	}
	var rejection *guardRejection
	if !errors.As(err, &rejection) || rejection.Error() != "closure rejected" {
		t.Fatalf("read-only check error = %v", err)
	}
	var current contracts.ResourceClosure
	if revision, getErr := db.Get(ctx, "closure", id, &current); getErr != nil || revision != 1 {
		t.Fatalf("guard changed closure: revision=%d err=%v", revision, getErr)
	}
}

func TestClosureBatchConflictLeavesMemoryUnchanged(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace = "workspace_test"
	missing := int64(1)
	err := db.Batch(ctx, []Doc{
		{Kind: "closure", ID: "closure_new", Workspace: workspace, Value: testClosure("closure_new", "run_owner"), CreateOnly: true},
		{Kind: "run", ID: "run_missing", Workspace: workspace, Value: map[string]any{"runId": "run_missing"}, Expected: &missing},
	}, "", "", nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("batch error = %v, want ErrConflict", err)
	}
	var current contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", "closure_new", &current); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back closure get = %v, want ErrNotFound", err)
	}
}

func TestClosureListOwnedFiltersOwners(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace = "workspace_test"
	for _, closure := range []contracts.ResourceClosure{
		testClosure("closure_owner_one", "owner_one"),
		testClosure("closure_owner_two", "owner_two"),
	} {
		if err := db.Put(ctx, "closure", closure.ResourceID, workspace, closure); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.ListOwned(ctx, "closure", workspace, "owner_one")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("owned closures = %d, want 1", len(rows))
	}
	var closure contracts.ResourceClosure
	if err := contracts.DecodeJSON(rows[0], &closure); err != nil {
		t.Fatal(err)
	}
	if closure.ResourceID != "closure_owner_one" {
		t.Fatalf("owned closure = %#v", closure)
	}
	if _, err := db.ListOwned(ctx, "closure", workspace); err == nil {
		t.Fatal("missing owners was accepted")
	}
	if _, err := db.ListOwned(ctx, "closure", workspace, ""); err == nil {
		t.Fatal("empty owner was accepted")
	}
}

func TestClosureActiveRuntimeResourcesTracksClose(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, id = "workspace_test", "closure_runtime"
	if err := db.Put(ctx, "closure", id, workspace, testClosure(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	contains := func() bool {
		resources, err := db.LiveRuntimeResources(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, resource := range resources {
			if resource.Kind == "closure" && resource.ID == id && resource.Workspace == workspace {
				return true
			}
		}
		return false
	}
	if !contains() {
		t.Fatal("pending critical closure is not a live runtime resource")
	}
	closed := testClosure(id, "run_owner")
	closed.Status = "closed"
	revision := int64(1)
	if err := db.Batch(ctx, []Doc{{Kind: "closure", ID: id, Workspace: workspace, Value: closed, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if contains() {
		t.Fatal("closed closure is still a live runtime resource")
	}
}

func TestResetRuntimeStateClearsClosures(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	if err := db.Put(ctx, "closure", "closure_old", "workspace_test", testClosure("closure_old", "run_owner")); err != nil {
		t.Fatal(err)
	}
	if err := db.ResetRuntimeState(ctx); err != nil {
		t.Fatal(err)
	}
	var closure contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", "closure_old", &closure); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset closure get = %v, want ErrNotFound", err)
	}
	rows, err := db.List(ctx, "closure", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("closures after reset = %d, want 0", len(rows))
	}
}

func TestRecordingSessionUsesMemoryStore(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, id = "workspace_test", "recording_session"
	session := contracts.RecordingSession{RecordingID: id, WorkspaceID: workspace, State: "recording"}

	if err := db.Put(ctx, "recording_session", id, workspace, session); err != nil {
		t.Fatal(err)
	}
	var current contracts.RecordingSession
	if revision, err := db.Get(ctx, "recording_session", id, &current); err != nil || revision != 1 {
		t.Fatalf("get revision = %d, err = %v", revision, err)
	}
	if current.RecordingID != id || current.State != "recording" {
		t.Fatalf("recording session = %#v", current)
	}
	var count int
	if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM docs WHERE kind='recording_session'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("durable recording_session rows = %d, want 0", count)
	}

	revision := int64(1)
	current.State = "stopped"
	if err := db.Batch(ctx, []Doc{{Kind: "recording_session", ID: id, Workspace: workspace, Value: current, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Get(ctx, "recording_session", id, &current); err != nil || got != 2 || current.State != "stopped" {
		t.Fatalf("updated revision = %d, session = %#v, err = %v", got, current, err)
	}

	if err := db.DeleteDoc(ctx, "recording_session", id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "recording_session", id, &current); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted recording session get = %v, want ErrNotFound", err)
	}
}

func TestClosureBlocksStudioHistory(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, draftID, closureID = "workspace_test", "draft_blocked", "closure_draft"
	if err := db.Put(ctx, "case_draft", draftID, workspace, map[string]any{"draftId": draftID}); err != nil {
		t.Fatal(err)
	}
	closure := testClosure(closureID, draftID)
	closure.OwnerScope = "studio"
	if err := db.Put(ctx, "closure", closureID, workspace, closure); err != nil {
		t.Fatal(err)
	}
	blocked, err := db.StudioHistoryBlockers(ctx, workspace, []contracts.StudioHistoryDeletion{
		{Collection: "drafts", DocumentID: draftID, Revision: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if blocked["case_draft:"+draftID] != "STUDIO_HISTORY_RESOURCE_ACTIVE" {
		t.Fatalf("studio blockers = %#v", blocked)
	}
	rows, err := db.StudioHistoryBlockerRows(ctx, workspace, "drafts", draftID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows.Items) != 1 {
		t.Fatalf("studio blocker rows = %#v", rows.Items)
	}
	item := rows.Items[0]
	if item.Kind != "case_draft" || item.DocumentID != draftID || item.MatchedOwnerID != closureID ||
		item.ReferencePath != "$.ownerId" || item.CurrentStatus != "pending" || item.ResourceKind != "worker_process" {
		t.Fatalf("closure blocker row = %#v", item)
	}
}

func TestClosureBlocksWorkspaceRetirement(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const sourceID, targetID, closureID = "workspace_source", "workspace_target", "closure_retire"
	if err := db.Put(ctx, "workspace", sourceID, sourceID, contracts.Workspace{WorkspaceID: sourceID}); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "workspace", targetID, targetID, contracts.Workspace{WorkspaceID: targetID}); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "closure", closureID, sourceID, testClosure(closureID, "run_owner")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetireWorkspace(ctx, contracts.Workspace{WorkspaceID: sourceID}, 1, contracts.Workspace{WorkspaceID: targetID}, 1); err == nil || err.Error() != "WORKSPACE_RESOURCE_ACTIVE" {
		t.Fatalf("retirement with live closure = %v", err)
	}
	closed := testClosure(closureID, "run_owner")
	closed.Status = "closed"
	revision := int64(1)
	if err := db.Batch(ctx, []Doc{{Kind: "closure", ID: closureID, Workspace: sourceID, Value: closed, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	retired, err := db.RetireWorkspace(ctx, contracts.Workspace{WorkspaceID: sourceID}, 1, contracts.Workspace{WorkspaceID: targetID}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if retired.RetiredInto != targetID {
		t.Fatalf("retired workspace = %#v", retired)
	}
}
