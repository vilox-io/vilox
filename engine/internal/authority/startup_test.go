package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"path/filepath"
	"testing"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func putTestDocument(t *testing.T, db *store.Store, kind, id, workspace string, value any) {
	t.Helper()
	if err := db.Put(context.Background(), kind, id, workspace, value); err != nil {
		t.Fatal(err)
	}
}

func TestSettleAppFailureReleasesExactOwner(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	workspace := "workspace_test"
	deviceID := "device_test"
	holdID := "hold_test"
	operationID := "app_operation_test"
	now := store.Now()

	putTestDocument(t, db, "device", deviceID, "", contracts.Device{DeviceID: deviceID, Platform: "ios", Kind: "simulator", Epoch: "1", HoldID: holdID})
	putTestDocument(t, db, "hold", holdID, workspace, contracts.Hold{HoldID: holdID, DeviceID: deviceID, WorkspaceID: workspace, OwnerID: operationID, OwnerKind: "management", Epoch: "1", State: "active"})
	putTestDocument(t, db, "app_operation", operationID, workspace, contracts.AppOperation{
		OperationID: operationID, DeviceID: deviceID, WorkspaceID: workspace, PrincipalID: "operator_test",
		Action: "launch", State: "dispatching", HoldID: holdID, EngineInstance: "studio_test",
		CreatedAt: now, UpdatedAt: now, RequestHash: "request_hash",
	})
	putTestDocument(t, db, "closure", operationID, workspace, contracts.ResourceClosure{
		ResourceID: operationID, Kind: "app_operation", OwnerScope: "management", OwnerID: operationID,
		DeviceID: deviceID, Critical: true, Status: "pending",
	})

	op := contracts.AppOperation{OperationID: operationID, DeviceID: deviceID, WorkspaceID: workspace, HoldID: holdID}
	result, err := a.settleAppOperation(op, "", errors.New("PLATFORM_COMMAND_FAILED"))
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || result.ErrorCode != "PLATFORM_COMMAND_FAILED" {
		t.Fatalf("failure result = %#v", result)
	}
	var device contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &device); err != nil {
		t.Fatal(err)
	}
	if device.HoldID != "" {
		t.Fatalf("device still points at failed operation hold %q", device.HoldID)
	}
	var hold contracts.Hold
	if _, err := db.GetInWorkspace(ctx, "hold", holdID, workspace, &hold); err != nil {
		t.Fatal(err)
	}
	if hold.State != "released" {
		t.Fatalf("failed operation hold state = %q", hold.State)
	}
}

func TestSettleAppFailureDoesNotClobberNewerOwner(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	workspace := "workspace_test"
	deviceID := "device_test"
	oldHoldID := "hold_old"
	newHoldID := "hold_new"
	operationID := "app_operation_old"
	now := store.Now()

	putTestDocument(t, db, "device", deviceID, "", contracts.Device{DeviceID: deviceID, Platform: "ios", Kind: "simulator", Epoch: "1", HoldID: newHoldID})
	putTestDocument(t, db, "hold", oldHoldID, workspace, contracts.Hold{HoldID: oldHoldID, DeviceID: deviceID, WorkspaceID: workspace, OwnerID: operationID, OwnerKind: "management", Epoch: "1", State: "active"})
	putTestDocument(t, db, "hold", newHoldID, workspace, contracts.Hold{HoldID: newHoldID, DeviceID: deviceID, WorkspaceID: workspace, OwnerID: "app_operation_new", OwnerKind: "management", Epoch: "1", State: "active"})
	putTestDocument(t, db, "app_operation", operationID, workspace, contracts.AppOperation{
		OperationID: operationID, DeviceID: deviceID, WorkspaceID: workspace, PrincipalID: "operator_test",
		Action: "launch", State: "dispatching", HoldID: oldHoldID, EngineInstance: "studio_test",
		CreatedAt: now, UpdatedAt: now, RequestHash: "request_hash",
	})
	putTestDocument(t, db, "closure", operationID, workspace, contracts.ResourceClosure{
		ResourceID: operationID, Kind: "app_operation", OwnerScope: "management", OwnerID: operationID,
		DeviceID: deviceID, Critical: true, Status: "pending",
	})

	op := contracts.AppOperation{OperationID: operationID, DeviceID: deviceID, WorkspaceID: workspace, HoldID: oldHoldID}
	if _, err := a.settleAppOperation(op, "", errors.New("PLATFORM_COMMAND_FAILED")); err == nil || err.Error() != "APP_OPERATION_OWNER_CHANGED" {
		t.Fatalf("newer owner conflict = %v", err)
	}
	var device contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &device); err != nil {
		t.Fatal(err)
	}
	if device.HoldID != newHoldID {
		t.Fatalf("newer device owner was clobbered: %q", device.HoldID)
	}
	var hold contracts.Hold
	if _, err := db.GetInWorkspace(ctx, "hold", newHoldID, workspace, &hold); err != nil {
		t.Fatal(err)
	}
	if hold.State != "active" {
		t.Fatalf("newer hold state = %q", hold.State)
	}
}
