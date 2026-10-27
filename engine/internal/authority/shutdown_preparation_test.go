package authority

import (
	"context"
	"reflect"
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

func TestShutdownClosesFencedIdleExecutorWithoutChangingItsHistoricalInputOrHold(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	record := completedBindingFixture(t, a, id, "w")
	record.StudioInstance = a.studioInstance
	record.Resources = []contracts.ResourceClosure{{ResourceID: record.PreparationID + ":transport", Kind: "fixture_transport", OwnerScope: "studio", OwnerID: record.PreparationID, DeviceID: id, Critical: true, Status: "pending"}}
	record.Steps = []contracts.PreparationStep{{StepID: record.PreparationID + ":bind", Kind: "fixture_bind", State: "completed", ResourceIDs: []string{record.Resources[0].ResourceID}}}
	ctx := context.Background()
	device := capturedDevice(t, a, ctx, id)
	device.Fenced, device.HoldID = true, "original-hold"
	hold := contracts.Hold{HoldID: device.HoldID, DeviceID: id, WorkspaceID: "w", OwnerKind: "manual", OwnerID: "original-owner", State: "needs_attention"}
	input := contracts.NativeInput{InputID: "original-web-input", DeviceID: id, OwnerID: hold.OwnerID, HoldID: hold.HoldID, SessionID: device.SessionID, Operation: "web.fill", StudioState: "dispatching", Settlement: "interrupted", CertaintyMode: "verified_tool_receipt"}
	for _, doc := range []struct {
		kind, id, workspace string
		value               any
	}{
		{"preparation", record.PreparationID, "w", record},
		{"device", id, "", device},
		{"hold", hold.HoldID, "w", hold},
		{"input", input.InputID, "w", input},
	} {
		if err := a.Store.Put(ctx, doc.kind, doc.id, doc.workspace, doc.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.CloseIdlePreparations(ctx); err != nil || len(p.closed) == 0 {
		t.Fatal("durable unknown prevented local producer closure", err, p.closed)
	}
	var original contracts.NativeInput
	var originalHold contracts.Hold
	if _, err := a.Store.Get(ctx, "input", input.InputID, &original); err != nil || !reflect.DeepEqual(original, input) {
		t.Fatal("closing executor rewrote uncertain input", original, err)
	}
	if _, err := a.Store.Get(ctx, "hold", hold.HoldID, &originalHold); err != nil || !reflect.DeepEqual(originalHold, hold) {
		t.Fatal("closing executor released original owner", originalHold, err)
	}
	current := capturedDevice(t, a, ctx, id)
	if !current.Fenced || current.HoldID != hold.HoldID || a.releaseResolved(ctx, input) {
		t.Fatal("executor closure was used as Web input completion", current)
	}
	var closed contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", record.PreparationID, &closed); err != nil || closed.State != "resources_closed" {
		t.Fatal(closed, err)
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
