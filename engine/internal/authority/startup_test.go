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

func TestResetOnStartTerminatesPersistedFailedAppLaunch(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	workspace := "workspace_test"
	deviceID := "device_test"
	holdID := "hold_test"
	operationID := "app_operation_test"
	now := store.Now()

	putTestDocument(t, db, "workspace", workspace, "", contracts.Workspace{WorkspaceID: workspace})
	putTestDocument(t, db, "device", deviceID, "", contracts.Device{
		DeviceID: deviceID,
		Platform: "ios",
		Kind:     "simulator",
		Epoch:    "1",
		Fenced:   true,
		HoldID:   holdID,
		Control:  contracts.DeviceControl{Status: "needs_attention", CheckedAt: now},
	})
	putTestDocument(t, db, "hold", holdID, workspace, contracts.Hold{
		HoldID:      holdID,
		DeviceID:    deviceID,
		WorkspaceID: workspace,
		OwnerID:     operationID,
		OwnerKind:   "management",
		Epoch:       "1",
		State:       "needs_attention",
		RenewedAt:   now,
	})
	putTestDocument(t, db, "app_operation", operationID, workspace, contracts.AppOperation{
		OperationID:    operationID,
		DeviceID:       deviceID,
		WorkspaceID:    workspace,
		PrincipalID:    "operator_test",
		Action:         "launch",
		AppID:          "dev.vilox.lab",
		State:          "failed",
		HoldID:         holdID,
		EngineInstance: "studio_test",
		CreatedAt:      now,
		UpdatedAt:      now,
		ErrorCode:      "PLATFORM_COMMAND_FAILED",
		RequestHash:    "request_hash",
		Resolution:     "unresolved",
	})
	putTestDocument(t, db, "closure", operationID, workspace, contracts.ResourceClosure{
		ResourceID: operationID,
		Kind:       "app_operation",
		OwnerScope: "management",
		OwnerID:    operationID,
		DeviceID:   deviceID,
		Critical:   true,
		Status:     "unresolved",
		Reason:     "PLATFORM_COMMAND_FAILED",
	})
	putTestDocument(t, db, "device_alias", deviceID, "", map[string]string{"alias": "我的iOS模拟器"})

	if err := a.ResetOnStart(ctx); err != nil {
		t.Fatal(err)
	}

	var device contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &device); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale device pointer survived startup reset: %v", err)
	}
	var alias map[string]string
	if _, err := db.Get(ctx, "device_alias", deviceID, &alias); err != nil {
		t.Fatal(err)
	}
	if alias["alias"] != "我的iOS模拟器" {
		t.Fatalf("durable alias changed: %#v", alias)
	}
	var hold contracts.Hold
	if _, err := db.GetInWorkspace(ctx, "hold", holdID, workspace, &hold); err != nil {
		t.Fatal(err)
	}
	if hold.State != "released" {
		t.Fatalf("stale hold state = %q", hold.State)
	}
	var operation contracts.AppOperation
	if _, err := db.GetInWorkspace(ctx, "app_operation", operationID, workspace, &operation); err != nil {
		t.Fatal(err)
	}
	if operation.State != "failed" || operation.ErrorCode != "PLATFORM_COMMAND_FAILED" || operation.Resolution != "terminal_error" {
		t.Fatalf("failed operation was not preserved as terminal: %#v", operation)
	}
	var closure contracts.ResourceClosure
	if _, err := db.GetInWorkspace(ctx, "closure", operationID, workspace, &closure); err != nil {
		t.Fatal(err)
	}
	if closure.Status != "closed" || closure.Reason != "PLATFORM_COMMAND_FAILED" || closure.ProofRef != operation.Proof {
		t.Fatalf("stale operation closure was not closed: %#v", closure)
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

func TestResetOnStartKeepsCompletedHistoryAndQueuesInterruptedReportOnly(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	workspace := "workspace_test"
	now := store.Now()

	putTestDocument(t, db, "workspace", workspace, "", contracts.Workspace{WorkspaceID: workspace})
	putTestDocument(t, db, "hold", "hold_released", workspace, contracts.Hold{
		HoldID: "hold_released", DeviceID: "device_completed", WorkspaceID: workspace,
		OwnerID: "run_completed", OwnerKind: "run", Epoch: "1", State: "released", ReleaseProof: "original-proof",
	})
	putTestDocument(t, db, "hold", "hold_active", workspace, contracts.Hold{
		HoldID: "hold_active", DeviceID: "device_interrupted", WorkspaceID: workspace,
		OwnerID: "run_interrupted", OwnerKind: "run", Epoch: "1", State: "active",
	})
	putTestDocument(t, db, "run", "run_completed", workspace, contracts.Run{
		RunID: "run_completed", WorkspaceID: workspace, Lifecycle: "passed", CreatedAt: now, SealedAt: now,
		Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{"passed"}, Flags: []string{}},
	})
	putTestDocument(t, db, "run", "run_interrupted", workspace, contracts.Run{
		RunID: "run_interrupted", WorkspaceID: workspace, Lifecycle: "executing", CreatedAt: now,
	})
	putTestDocument(t, db, "attempt", "attempt_completed", workspace, contracts.Attempt{
		AttemptID: "attempt_completed", RunID: "run_completed", Lifecycle: "passed", SealedAt: now,
		Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{"passed"}, Flags: []string{}},
	})
	putTestDocument(t, db, "attempt", "attempt_open", workspace, contracts.Attempt{
		AttemptID: "attempt_open", RunID: "run_interrupted", Lifecycle: "executing",
	})

	if err := a.ResetOnStart(ctx); err != nil {
		t.Fatal(err)
	}

	var completed contracts.Run
	if _, err := db.GetInWorkspace(ctx, "run", "run_completed", workspace, &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Lifecycle != "passed" || completed.SealedAt != now || completed.Verdict.Headline != "pass" {
		t.Fatalf("completed run changed: %#v", completed)
	}
	var completedAttempt contracts.Attempt
	if _, err := db.GetInWorkspace(ctx, "attempt", "attempt_completed", workspace, &completedAttempt); err != nil {
		t.Fatal(err)
	}
	if completedAttempt.Lifecycle != "passed" || completedAttempt.SealedAt != now {
		t.Fatalf("completed attempt changed: %#v", completedAttempt)
	}
	var released contracts.Hold
	if _, err := db.GetInWorkspace(ctx, "hold", "hold_released", workspace, &released); err != nil {
		t.Fatal(err)
	}
	if released.State != "released" || released.ReleaseProof != "original-proof" {
		t.Fatalf("released hold changed: %#v", released)
	}
	var interrupted contracts.Run
	if _, err := db.GetInWorkspace(ctx, "run", "run_interrupted", workspace, &interrupted); err != nil {
		t.Fatal(err)
	}
	if interrupted.Lifecycle != "failed" || interrupted.SealedAt == "" || len(interrupted.Verdict.Reasons) != 1 || interrupted.Verdict.Reasons[0] != "ENGINE_RESTARTED" {
		t.Fatalf("interrupted run was not sealed: %#v", interrupted)
	}
	var openAttempt contracts.Attempt
	if _, err := db.GetInWorkspace(ctx, "attempt", "attempt_open", workspace, &openAttempt); err != nil {
		t.Fatal(err)
	}
	if openAttempt.Lifecycle != "failed" || openAttempt.SealedAt == "" {
		t.Fatalf("interrupted attempt was not sealed: %#v", openAttempt)
	}
	rows, err := db.InterruptedRunsForReport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "run_interrupted" || rows[0].Workspace != workspace {
		t.Fatalf("report candidates = %#v", rows)
	}
}
