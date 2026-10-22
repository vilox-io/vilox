package authority

import (
	"context"
	"dev.vilox/engine/internal/lifecycle"
	"testing"
)

func TestNativeReconciliationCannotReleaseAnActiveExecutionSource(t *testing.T) {
	a, _, manual := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", manual.HoldID); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", manual.DeviceID, "running-owner", "run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	// The empty, complete native journal is terminal. The run source can still
	// issue future work, so that fact alone must not end its ownership.
	if err = a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err == nil {
		t.Fatal("native proof released an active execution source")
	}
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil || device.HoldID != hold.HoldID || !device.Fenced {
		t.Fatal(device, err)
	}
	if _, err = a.Acquire(ctx, "w", hold.DeviceID, "competing-owner", "manual"); err == nil {
		t.Fatal("another owner acquired the still-running device")
	}
	resource := lifecycle.DeviceExecutionResource(hold)
	resource.Status = "closed"
	resource.ProofRef = "test-execution-handler-returned"
	if err = a.Store.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
		t.Fatal(err)
	}
	if err = a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal("retired execution source could not recover", err)
	}
	device, err = a.Device(ctx, hold.DeviceID)
	if err != nil || device.HoldID != "" || device.Fenced {
		t.Fatal(device, err)
	}
}
