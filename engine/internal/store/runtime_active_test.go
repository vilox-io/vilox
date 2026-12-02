package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestActiveMemoryHoldIsRuntimeResource(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const (
		workspace = "workspace_hold_source"
		target    = "workspace_hold_target"
		holdID    = "hold_memory_active"
		deviceID  = "device_hold_memory"
	)
	for _, id := range []string{workspace, target} {
		if err := db.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id}); err != nil {
			t.Fatal(err)
		}
	}
	hold := contracts.Hold{
		HoldID: holdID, DeviceID: deviceID, WorkspaceID: workspace,
		OwnerID: "manual_owner", OwnerKind: "manual", Epoch: "1", State: "active",
	}
	device := contracts.Device{
		DeviceID: deviceID, Platform: "ios", Kind: "simulator", Epoch: "1", HoldID: holdID,
	}
	if err := db.Batch(ctx, []Doc{
		{Kind: "hold", ID: holdID, Workspace: workspace, Value: hold},
		{Kind: "device", ID: deviceID, Value: device},
	}, "hold.updated", holdID, nil); err != nil {
		t.Fatal(err)
	}

	devices, err := db.ControlledDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].DeviceID != deviceID {
		t.Fatalf("controlled devices = %#v", devices)
	}

	holds, err := db.ManualHoldsForSweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(holds) != 1 {
		t.Fatalf("manual holds = %#v", holds)
	}
	var stored contracts.Hold
	if err := contracts.DecodeJSON(holds[0], &stored); err != nil {
		t.Fatal(err)
	}
	if stored.HoldID != holdID {
		t.Fatalf("manual hold = %#v", stored)
	}

	resources, err := db.LiveRuntimeResources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, resource := range resources {
		if resource.Kind == "hold" && resource.ID == holdID && resource.Workspace == workspace {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("live resources = %#v", resources)
	}

	if _, err := db.RetireWorkspace(ctx,
		contracts.Workspace{WorkspaceID: workspace}, 1,
		contracts.Workspace{WorkspaceID: target}, 1,
	); err == nil || err.Error() != "WORKSPACE_RESOURCE_ACTIVE" {
		t.Fatalf("retirement with active memory hold = %v", err)
	}
}
