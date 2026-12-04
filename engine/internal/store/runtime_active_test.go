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
		holdID    = "hold_memory_active"
		deviceID  = "device_hold_memory"
	)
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
}
