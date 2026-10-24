package authority

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestDeviceOperationQueryUsesOriginalOwnersAndNeverScansUnrelatedHistory(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db, nil, nil)
	ctx := context.Background()
	input := contracts.NativeInput{InputID: "direct", OwnerID: "holder", DeviceID: "phone", Epoch: "1", SessionID: "executor", PayloadHash: "original", Operation: "tap", StudioState: "dispatching", Settlement: "interrupted", CreatedAt: "start"}
	app := contracts.AppOperation{OperationID: "app", DeviceID: "phone", WorkspaceID: "w", PrincipalID: "operator", Action: "launch", State: "settled_ok", HoldID: "app-hold", EngineInstance: "engine", CreatedAt: "start", UpdatedAt: "finish", RequestHash: "request"}
	outcome := contracts.NativeOperationOutcome{OperationID: "compound", Status: "partial", InputRefs: []string{"step"}, ObservationRefs: []string{}, EvidenceRefs: []string{}}
	compound := contracts.NativeOperationJournal{OperationID: "compound", DeviceID: "phone", WorkspaceID: "w", StartedAt: "start", FinishedAt: "finish", Outcome: outcome}
	for _, d := range []store.Doc{{Kind: "input", ID: input.InputID, Workspace: "w", Value: input}, {Kind: "app_operation", ID: app.OperationID, Workspace: "w", Value: app}, {Kind: "native_operation", ID: compound.OperationID, Workspace: "w", Value: compound}, {Kind: "input", ID: "unrelated-corrupt", Workspace: "w", Value: map[string]any{"inputId": []any{}}}} {
		if err := db.Put(ctx, d.Kind, d.ID, d.Workspace, d.Value); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := db.Seq(ctx)
	for id, state := range map[string]string{"direct": "interrupted", "app": "succeeded", "compound": "partial"} {
		operation, err := a.Operation(ctx, "w", id)
		if err != nil || operation.OperationID != id || operation.State != state || operation.DeviceID != "phone" {
			t.Fatal(operation, err)
		}
		if _, err := a.Operation(ctx, "another-workspace", id); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("operation escaped its workspace", err)
		}
	}
	after, _ := db.Seq(ctx)
	if after != before {
		t.Fatal("query changed execution records")
	}
	duplicate := input
	duplicate.InputID = app.OperationID
	if err := db.Put(ctx, "input", duplicate.InputID, "w", duplicate); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Operation(ctx, "w", app.OperationID); err == nil || err.Error() != "DEVICE_OPERATION_ID_CONFLICT" {
		t.Fatal("ambiguous operation ID silently selected a different owner", err)
	}
}
