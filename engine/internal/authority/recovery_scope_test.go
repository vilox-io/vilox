package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestAttemptCriticalBackendRetainsItsRunDeviceOwner(t *testing.T) {
	a, _, manual := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", manual.HoldID); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", manual.DeviceID, "run", "run")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w", AttemptIDs: []string{"attempt"}}); err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: hold.DeviceID}); err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "closure", "backend", "w", contracts.ResourceClosure{ResourceID: "backend", OwnerScope: "attempt", OwnerID: "attempt", DeviceID: hold.DeviceID, Kind: "backend_request", Critical: true, Status: "unresolved"}); err != nil {
		t.Fatal(err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err == nil {
		t.Fatal("run hold ignored attempt-owned critical backend")
	}
	if clear, err := a.ClosuresClearDevice(ctx, "run", "another-device"); err != nil || !clear {
		t.Fatal("unrelated device was blocked", clear, err)
	}
	if _, err = a.Stop(ctx, "w", capturedDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err == nil {
		t.Fatal("P-a bypassed related critical backend")
	}
}
