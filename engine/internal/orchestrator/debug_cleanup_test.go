package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

func TestDebugStoppedExecutionRequiresOriginalPreparationProofForReuse(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing preparation stays unresolved", true: "prepared native lifecycle closes"}[prepared], func(t *testing.T) {
			ctx := context.Background()
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ev, err := evidence.New(db)
			if err != nil {
				t.Fatal(err)
			}
			provider, err := testdevice.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer provider.Close()
			a := authority.New(db, ev, []providers.Provider{provider})
			if _, err = a.List(ctx, true); err != nil {
				t.Fatal(err)
			}
			if err = a.ProbeControls(ctx); err != nil {
				t.Fatal(err)
			}
			workspace := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
			if err = db.Put(ctx, "workspace", "w", "w", workspace); err != nil {
				t.Fatal(err)
			}
			if prepared {
				if _, err = a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"}); err != nil {
					t.Fatal(err)
				}
			}
			network := netplane.New(db, ev)
			defer network.Close()
			o := New(db, a, authz.New(db), ev, network, nil)
			run := contracts.Run{RunID: "debug-run", WorkspaceID: "w", Debug: true, DeviceIDs: []string{"fake-device"}, AttemptIDs: []string{}, CancelledDeviceIDs: []string{"fake-device"}, Lifecycle: "stopping"}
			_, _, finish, err := o.admitRun(ctx, "w", run.RunID)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			if err = db.Put(ctx, "run", run.RunID, "w", run); err != nil {
				t.Fatal(err)
			}
			hold, err := a.Acquire(ctx, "w", "fake-device", run.RunID, "run")
			if err != nil {
				t.Fatal(err)
			}
			if err = o.retireDeviceExecution(ctx, "w", hold); err != nil {
				t.Fatal(err)
			}
			if err = o.stopOwnedRunHold(ctx, "w", hold); err != nil {
				t.Fatal(err)
			}
			resources := o.closeRunDevices(ctx, run, map[string]contracts.Hold{"fake-device": hold})
			if prepared {
				completionReleased(t, o, hold, resources)
			} else {
				if !runCleanupUnresolved(resources) {
					t.Fatal("unprepared native lifecycle was declared closed", resources)
				}
				current, err := a.Hold(ctx, hold.HoldID, "w")
				if err != nil || current.State == "released" || current.ReleaseProof != "" {
					t.Fatal(current, err)
				}
				device, err := a.Device(ctx, hold.DeviceID)
				if err != nil || !device.Fenced || device.HoldID != hold.HoldID {
					t.Fatal(device, err)
				}
			}
			inputs, err := a.Inputs(ctx, run.RunID)
			if err != nil || len(inputs) != 0 {
				t.Fatal("debug cancellation invented an App operation", inputs, err)
			}
		})
	}
}
