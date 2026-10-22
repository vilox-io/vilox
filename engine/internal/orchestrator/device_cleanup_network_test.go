package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"testing"
)

func TestRunDeviceCleanupAttemptsOtherDeviceAfterExplicitFailure(t *testing.T) {
	o, _, _, _, _ := shutdownProviderFixture(t, func(first *testdevice.Provider) providers.Provider {
		second, err := testdevice.NewDevice(t.TempDir(), "second-device")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { second.Close() })
		return &testdevice.Multi{Devices: map[string]*testdevice.Provider{"fake-device": first, "second-device": second}}
	})
	ctx := context.Background()
	run, holds := completionRun(t, o, "fake-device", "second-device")
	first := holds["fake-device"]
	critical := contracts.ResourceClosure{ResourceID: "unresolved-first-device", Kind: "fixture", OwnerScope: "run", OwnerID: run.RunID, DeviceID: first.DeviceID, Critical: true, Status: "unresolved"}
	if err := o.Store.Put(ctx, "closure", critical.ResourceID, "w", critical); err != nil {
		t.Fatal(err)
	}
	// Only this isolated store's first device receipt is rejected. The other
	// device's native closure/release and inventory remain available.
	if _, err := o.Store.DB.Exec(`CREATE TRIGGER reject_first_device_receipt BEFORE INSERT ON docs WHEN NEW.kind='closure' AND NEW.id='` + first.HoldID + `' AND json_extract(NEW.body,'$.status')='unresolved' BEGIN SELECT RAISE(ABORT,'fixture-closure-write-failure'); END;`); err != nil {
		t.Fatal(err)
	}
	resources := o.closeRunDevices(ctx, run, holds)
	failure := false
	for _, resource := range resources {
		if resource.ResourceID == run.RunID+":closure_write" && resource.Status == "unresolved" {
			failure = true
		}
	}
	if !failure {
		t.Fatal("explicit failure was lost", resources)
	}
	released, err := o.Authority.Hold(ctx, holds["second-device"].HoldID, "w")
	if err != nil || released.State != "released" || released.ReleaseProof == "" {
		t.Fatal("first failure skipped other device cleanup", released, err)
	}
	retained, err := o.Authority.Hold(ctx, first.HoldID, "w")
	if err != nil || retained.State == "released" {
		t.Fatal("failed device was released", retained, err)
	}
}
