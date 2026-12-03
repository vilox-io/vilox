package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func openMemoryTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func testMemoryDocument(id, owner string) map[string]any {
	return map[string]any{
		"resourceId": id, "ownerScope": "run", "ownerId": owner,
		"status": "pending",
	}
}

func TestMemoryDocsPutGetAndRevision(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	const workspace, id = "workspace_test", "memory_resource"

	if err := db.Put(ctx, "input", id, workspace, testMemoryDocument(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	var current struct {
		ResourceID string `json:"resourceId"`
		OwnerID    string `json:"ownerId"`
		Status     string `json:"status"`
	}
	if revision, err := db.Get(ctx, "input", id, &current); err != nil || revision != 1 {
		t.Fatalf("get revision = %d, err = %v", revision, err)
	}
	if current.ResourceID != id || current.OwnerID != "run_owner" || current.Status != "pending" {
		t.Fatalf("memory document = %#v", current)
	}
	if revision, err := db.GetInWorkspace(ctx, "input", id, workspace, &current); err != nil || revision != 1 {
		t.Fatalf("workspace get revision = %d, err = %v", revision, err)
	}
	if _, err := db.GetInWorkspace(ctx, "input", id, "workspace_other", &current); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace get = %v, want ErrNotFound", err)
	}
	if _, err := db.GetScoped(ctx, "input", id, workspace, &current); err != nil {
		t.Fatalf("scoped get: %v", err)
	}

	updated := testMemoryDocument(id, "run_owner")
	updated["status"] = "closed"
	if err := db.Put(ctx, "input", id, workspace, updated); err != nil {
		t.Fatal(err)
	}
	if revision, err := db.Get(ctx, "input", id, &current); err != nil || revision != 2 {
		t.Fatalf("updated revision = %d, err = %v", revision, err)
	}
	if current.Status != "closed" {
		t.Fatalf("updated memory document = %#v", current)
	}
}

func TestMemoryDocsCreateOnlyAndExpectedConflicts(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	const workspace, id = "workspace_test", "memory_resource"

	if err := db.Put(ctx, "input", id, workspace, testMemoryDocument(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	if err := db.Batch(ctx, []Doc{{Kind: "input", ID: id, Workspace: workspace, Value: testMemoryDocument(id, "run_owner"), CreateOnly: true}}, "", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create = %v, want ErrConflict", err)
	}
	wrong := int64(7)
	if err := db.Batch(ctx, []Doc{{Kind: "input", ID: id, Workspace: workspace, Value: testMemoryDocument(id, "run_owner"), Expected: &wrong}}, "", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong expected = %v, want ErrConflict", err)
	}
	revision := int64(1)
	updated := testMemoryDocument(id, "run_owner")
	updated["status"] = "closed"
	if err := db.Batch(ctx, []Doc{{Kind: "input", ID: id, Workspace: workspace, Value: updated, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatalf("expected update: %v", err)
	}
	var current struct {
		Status string `json:"status"`
	}
	if got, err := db.Get(ctx, "input", id, &current); err != nil || got != 2 || current.Status != "closed" {
		t.Fatalf("expected update result revision=%d document=%#v err=%v", got, current, err)
	}
}

func TestMemoryDocsReadOnlyCheckRunsAndRejects(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	const workspace, id = "workspace_test", "memory_resource"

	if err := db.Put(ctx, "input", id, workspace, testMemoryDocument(id, "run_owner")); err != nil {
		t.Fatal(err)
	}
	called := false
	err := db.Batch(ctx, []Doc{{Kind: "input", ID: id, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
		called = true
		return errors.New("memory rejected")
	}}}, "", "", nil)
	if !called {
		t.Fatal("read-only memory check was not called")
	}
	var rejection *guardRejection
	if !errors.As(err, &rejection) || rejection.Error() != "memory rejected" {
		t.Fatalf("read-only check error = %v", err)
	}
	var current struct {
		Status string `json:"status"`
	}
	if revision, getErr := db.Get(ctx, "input", id, &current); getErr != nil || revision != 1 {
		t.Fatalf("guard changed memory document: revision=%d err=%v", revision, getErr)
	}
}

func TestMemoryDocsBatchConflictLeavesMemoryUnchanged(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	const workspace = "workspace_test"
	missing := int64(1)
	err := db.Batch(ctx, []Doc{
		{Kind: "input", ID: "memory_new", Workspace: workspace, Value: testMemoryDocument("memory_new", "run_owner"), CreateOnly: true},
		{Kind: "run", ID: "run_missing", Workspace: workspace, Value: map[string]any{"runId": "run_missing"}, Expected: &missing},
	}, "", "", nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("batch error = %v, want ErrConflict", err)
	}
	if _, err := db.Get(ctx, "input", "memory_new", &map[string]any{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back memory get = %v, want ErrNotFound", err)
	}
}

func TestMemoryDocsListOwnedFiltersOwners(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	const workspace = "workspace_test"
	for _, id := range []string{"memory_owner_one", "memory_owner_two"} {
		owner := "owner_one"
		if id == "memory_owner_two" {
			owner = "owner_two"
		}
		if err := db.Put(ctx, "input", id, workspace, testMemoryDocument(id, owner)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.ListOwned(ctx, "input", workspace, "owner_one")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("owned memory documents = %d, want 1", len(rows))
	}
	var document struct {
		ResourceID string `json:"resourceId"`
	}
	if err := contracts.DecodeJSON(rows[0], &document); err != nil {
		t.Fatal(err)
	}
	if document.ResourceID != "memory_owner_one" {
		t.Fatalf("owned memory document = %#v", document)
	}
	if _, err := db.ListOwned(ctx, "input", workspace); err == nil {
		t.Fatal("missing owners was accepted")
	}
	if _, err := db.ListOwned(ctx, "input", workspace, ""); err == nil {
		t.Fatal("empty owner was accepted")
	}
}

func TestResetRuntimeStateClearsMemory(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
	if err := db.Put(ctx, "input", "memory_old", "workspace_test", testMemoryDocument("memory_old", "run_owner")); err != nil {
		t.Fatal(err)
	}
	if err := db.ResetRuntimeState(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "input", "memory_old", &map[string]any{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset memory get = %v, want ErrNotFound", err)
	}
	rows, err := db.List(ctx, "input", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("memory documents after reset = %d, want 0", len(rows))
	}
}

func TestRecordingSessionUsesMemoryStore(t *testing.T) {
	ctx := context.Background()
	db := openMemoryTestStore(t)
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
