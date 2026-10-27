package main

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

func TestRunShutdownRequiresSealedStoreRecords(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err = db.Put(ctx, "run", "unfinished", "workspace", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err == nil || err.Error() != "RUN_SHUTDOWN_UNSEALED" {
		t.Fatal("normal stop inherited an unfinished run", err)
	}
	if err = db.Put(ctx, "run", "unfinished", "workspace", map[string]any{"sealedAt": "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err == nil {
		t.Fatal("run inventory failure was treated as successful shutdown")
	}
}

type offlineShutdownDevice struct {
	*testdevice.Provider
	closes int
}

func (p *offlineShutdownDevice) ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error) {
	p.closes++
	return "", errors.New("DEVICE_OFFLINE")
}

func TestEngineShutdownKeepsOfflineDeviceObligationsWithoutFakingClosure(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &offlineShutdownDevice{Provider: base}
	a := authority.New(db, ev, []providers.Provider{p})
	ctx := context.Background()
	devices, err := a.List(ctx, true)
	if err != nil || len(devices) != 1 {
		t.Fatal(devices, err)
	}
	prepared, err := a.Prepare(ctx, devices[0].DeviceID, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	var record contracts.PreparationRecord
	if _, err = db.Get(ctx, "preparation", prepared.Device.PreparationID, &record); err != nil {
		t.Fatal(err)
	}
	resource := contracts.ResourceClosure{ResourceID: record.PreparationID + ":remote", Kind: "isolated_transport", OwnerScope: "studio", OwnerID: record.PreparationID, DeviceID: record.DeviceID, Critical: true, Status: "pending"}
	record.Resources = append(record.Resources, resource)
	record.Steps[0].ResourceIDs = append(record.Steps[0].ResourceIDs, resource.ResourceID)
	if err = db.Put(ctx, "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	orch := orchestrator.New(db, a, nil, ev, n, nil)
	if err = shutdownEngine(ctx, orch, a, n, providers.NewProcesses(), db); err != nil {
		t.Fatal("an offline device blocked a locally quiescent Engine", err)
	}
	var current contracts.PreparationRecord
	if _, err = db.Get(ctx, "preparation", record.PreparationID, &current); err != nil || current.State == "resources_closed" || p.closes != 1 {
		t.Fatal("pending device cleanup was lost or repeated", current, p.closes, err)
	}
	pending, err := db.LiveRuntimeResources(ctx)
	if err != nil || len(pending) == 0 {
		t.Fatal("the next Engine lost its recovery obligations", pending, err)
	}
}
