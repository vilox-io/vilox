package store

import (
	"context"
	"testing"
)

func TestMemoryDocumentsBumpEvidenceReferenceRevision(t *testing.T) {
	ctx := context.Background()

	t.Run("hold", func(t *testing.T) {
		db := openEvidenceRevisionTestStore(t)
		workspace := "workspace_hold"
		before := evidenceRevision(t, db, workspace)
		if err := db.Batch(ctx, []Doc{{Kind: "hold", ID: "hold_1", Workspace: workspace, Value: map[string]any{"holdId": "hold_1"}}}, "hold.acquired", "hold_1", nil); err != nil {
			t.Fatal(err)
		}
		if after := evidenceRevision(t, db, workspace); after != before+1 {
			t.Fatalf("hold revision = %d, want %d", after, before+1)
		}
	})

	t.Run("preparation", func(t *testing.T) {
		db := openEvidenceRevisionTestStore(t)
		const workspace, captureWorkspace, preparationID = "workspace_preparation", "workspace_capture", "preparation_1"
		if err := db.Put(ctx, "android_capture", "android_capture_1", captureWorkspace, map[string]any{
			"sourceRetirement": map[string]any{
				"input": map[string]any{"preparationId": preparationID},
			},
		}); err != nil {
			t.Fatal(err)
		}
		before := evidenceRevision(t, db, workspace)
		beforeCapture := evidenceRevision(t, db, captureWorkspace)
		if err := db.Batch(ctx, []Doc{{Kind: "preparation", ID: preparationID, Workspace: workspace, Value: map[string]any{"preparationId": preparationID}}}, "device.preparation_started", "device_1", nil); err != nil {
			t.Fatal(err)
		}
		if after := evidenceRevision(t, db, workspace); after != before+1 {
			t.Fatalf("preparation revision = %d, want %d", after, before+1)
		}
		if after := evidenceRevision(t, db, captureWorkspace); after != beforeCapture+1 {
			t.Fatalf("capture workspace revision = %d, want %d", after, beforeCapture+1)
		}
	})

	t.Run("act input", func(t *testing.T) {
		db := openEvidenceRevisionTestStore(t)
		workspace := "workspace_input"
		before := evidenceRevision(t, db, workspace)
		if err := db.Batch(ctx, []Doc{{Kind: "input", ID: "input_1", Workspace: workspace, Value: map[string]any{"inputId": "input_1", "operation": "act"}}}, "input.created", "input_1", nil); err != nil {
			t.Fatal(err)
		}
		if after := evidenceRevision(t, db, workspace); after != before+1 {
			t.Fatalf("act input revision = %d, want %d", after, before+1)
		}
	})
}

func openEvidenceRevisionTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func evidenceRevision(t *testing.T, db *Store, workspace string) int64 {
	t.Helper()
	revision, err := db.EvidenceReferenceRevision(context.Background(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}
