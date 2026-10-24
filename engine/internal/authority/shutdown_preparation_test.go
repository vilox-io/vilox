package authority

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestShutdownClosesItsIdleNativePreparation(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	record := completedBindingFixture(t, a, id, "w")
	record.StudioInstance = a.studioInstance
	record.Resources = []contracts.ResourceClosure{{ResourceID: record.PreparationID + ":transport", Kind: "fixture_transport", OwnerScope: "studio", OwnerID: record.PreparationID, DeviceID: id, Critical: true, Status: "pending"}}
	record.Steps = []contracts.PreparationStep{{StepID: record.PreparationID + ":bind", Kind: "fixture_bind", State: "completed", ResourceIDs: []string{record.Resources[0].ResourceID}}}
	if err := a.Store.Put(context.Background(), "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	if err := a.CloseIdlePreparations(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(p.closed) == 0 {
		t.Fatal("shutdown left its native producer running")
	}
	current := capturedDevice(t, a, context.Background(), id)
	if current.PreparationID != "" {
		t.Fatal("closed preparation remained current", current)
	}
}

func TestShutdownDoesNotCloseNativeInputOwnership(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	record := completedBindingFixture(t, a, id, "w")
	record.StudioInstance = a.studioInstance
	record.Resources = []contracts.ResourceClosure{{ResourceID: record.PreparationID + ":transport", Kind: "fixture_transport", OwnerScope: "studio", OwnerID: record.PreparationID, DeviceID: id, Critical: true, Status: "pending"}}
	record.Steps = []contracts.PreparationStep{{StepID: record.PreparationID + ":bind", Kind: "fixture_bind", State: "completed", ResourceIDs: []string{record.Resources[0].ResourceID}}}
	ctx := context.Background()
	if err := a.Store.Put(ctx, "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	device := capturedDevice(t, a, ctx, id)
	device.HoldID, device.ActiveInputID = "still-owned", "unresolved-input"
	if err := a.Store.Put(ctx, "device", id, "", device); err != nil {
		t.Fatal(err)
	}
	if err := a.CloseIdlePreparations(ctx); err == nil || len(p.closed) != 0 {
		t.Fatal("shutdown closed an active owner", err, p.closed)
	}
	current := capturedDevice(t, a, ctx, id)
	if current.HoldID != device.HoldID || current.ActiveInputID != device.ActiveInputID {
		t.Fatal("shutdown discarded the original input", current)
	}
}
