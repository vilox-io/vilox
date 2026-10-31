package authority

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
)

func requireRetiredPreparation(t *testing.T, d contracts.Device) {
	t.Helper()
	if d.PreparationID != "" || d.SessionID != "" || d.ConnectionGeneration != "" || d.Fenced || d.HoldID != "" || d.ActiveInputID != "" || d.Control.Status != "needs_attention" || d.Readiness["program"].Status != "needs_setup" {
		t.Fatal("closed preparation remains published", d)
	}
}

func TestResetAfterPreparationClosureDoesNotFenceUnpreparedDevice(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	before := capturedDevice(t, a, ctx, device)
	if _, err = a.ResetExecution(ctx, "w", before); err == nil || err.Error() != "NATIVE_TRANSPORT_NOT_PREPARED" {
		t.Fatal("reset of an unprepared device was accepted", err)
	}
	if after := capturedDevice(t, a, ctx, device); !reflect.DeepEqual(before, after) {
		t.Fatal("rejected reset changed the retired device", before, after)
	}
	fresh, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil || fresh.Device.Fenced || fresh.Device.PreparationID == prepared.Device.PreparationID || fresh.Device.SessionID == "" {
		t.Fatal("rejected reset prevented a new preparation", fresh, err)
	}
	if len(p.closed) != 1 || len(p.Commands()) != 0 {
		t.Fatal("rejected reset repeated native work", p.closed, p.Commands())
	}
}

func TestExplicitPreparationRebuildsFencedUnpreparedConnection(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	unprepared := capturedDevice(t, a, ctx, device)
	unprepared.Fenced = true
	if err = a.Store.Put(ctx, "device", device, "", unprepared); err != nil {
		t.Fatal(err)
	}
	fresh, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil || fresh.Device.Fenced || fresh.Device.SessionID == "" || fresh.Device.PreparationID == prepared.Device.PreparationID {
		t.Fatal("explicit preparation did not publish its own new connection", fresh, err)
	}
	var old contracts.PreparationRecord
	if _, err = a.Store.Get(ctx, "preparation", prepared.Device.PreparationID, &old); err != nil || old.State != "resources_closed" || !reflect.DeepEqual(old.CandidateDevice, prepared.Device) {
		t.Fatal("new preparation changed the closed source history", old, err)
	}
	if len(p.closed) != 1 || len(p.Commands()) != 0 {
		t.Fatal("new preparation replayed input or closed the old source again", p.closed, p.Commands())
	}
}

func TestStopManualOnUnpreparedDeviceDoesNotTrapItsHold(t *testing.T) {
	a, provider, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	before := capturedDevice(t, a, ctx, device)
	if before.SessionID != "" || before.PreparationID != "" || before.Fenced {
		t.Fatal("fixture did not represent an unprepared device", before)
	}
	hold, err := a.Acquire(ctx, "w", device, "audit-operator", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StopManual(ctx, "w", device, hold.HoldID, "audit-operator"); err != nil {
		t.Fatal("stopping an unprepared manual owner failed", err)
	}
	afterStop := capturedDevice(t, a, ctx, device)
	if afterStop.Fenced || afterStop.HoldID != hold.HoldID || afterStop.SessionID != "" || afterStop.PreparationID != "" {
		t.Fatal("stop changed an unprepared owner into a trapped fence", afterStop)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal("unprepared manual hold could not be released", err)
	}
	fresh, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil || fresh.Device.Fenced || fresh.Device.SessionID == "" || fresh.Device.PreparationID == prepared.Device.PreparationID {
		t.Fatal("released unprepared device could not be prepared", fresh, err)
	}
	if len(provider.Commands()) != 0 {
		t.Fatal("unprepared stop/release replayed native work", provider.Commands())
	}
}

func TestReleaseUnpreparedFenceRequiresClosedSourcesAndResolvedInputs(t *testing.T) {
	for _, pendingSource := range []string{"none", "input", "closure"} {
		t.Run(pendingSource, func(t *testing.T) {
			a, p, device := bindingLifecycleFixture(t)
			ctx := context.Background()
			prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID); err != nil {
				t.Fatal(err)
			}
			hold, err := a.Acquire(ctx, "w", device, "operator", "manual")
			if err != nil {
				t.Fatal(err)
			}
			current := capturedDevice(t, a, ctx, device)
			current.Fenced = true
			if err = a.Store.Put(ctx, "device", device, "", current); err != nil {
				t.Fatal(err)
			}
			if pendingSource == "input" {
				input := contracts.NativeInput{InputID: "unknown", OwnerID: hold.OwnerID, DeviceID: device,
					SessionID: "unconfirmed-native-session", Settlement: "interrupted", CertaintyMode: "native_rpc"}
				if err = a.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
					t.Fatal(err)
				}
			}
			if pendingSource == "closure" {
				resource := contracts.ResourceClosure{ResourceID: "producer", OwnerScope: "manual", OwnerID: hold.OwnerID,
					DeviceID: device, Kind: "native_transport", Critical: true, Status: "unresolved"}
				if err = a.Store.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
					t.Fatal(err)
				}
			}
			err = a.Release(ctx, "w", hold.HoldID)
			if pendingSource != "none" {
				if err == nil || !capturedDevice(t, a, ctx, device).Fenced {
					t.Fatal("unresolved source was released", err)
				}
				return
			}
			if err != nil {
				t.Fatal("a retired device retained an owner solely because of its fence flag", err)
			}
			closed, err := a.Hold(ctx, hold.HoldID, "w")
			if err != nil || closed.State != "released" || closed.ReleaseProof == "" {
				t.Fatal(closed, err)
			}
			if !capturedDevice(t, a, ctx, device).Fenced {
				t.Fatal("releasing ownership reopened the native connection")
			}
			if _, err = a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
			if len(p.Commands()) != 0 {
				t.Fatal("releasing an unprepared owner dispatched input", p.Commands())
			}
			var historical contracts.PreparationRecord
			if _, err = a.Store.Get(ctx, "preparation", prepared.Device.PreparationID, &historical); err != nil || historical.State != "resources_closed" {
				t.Fatal(historical, err)
			}
		})
	}
}

func TestPreparationRetirementAllowsAppManagementWithoutNativeControl(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("App source identity requires macOS libproc")
	}
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID)
	if err != nil || closed.State != "resources_closed" {
		t.Fatal(closed, err)
	}
	current, err := a.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	requireRetiredPreparation(t, current)
	if !reflect.DeepEqual(closed.CandidateDevice, prepared.Device) || closed.BindingProof["fixtureOwner"] != prepared.Device.PreparationID {
		t.Fatal("retirement changed the historical binding", closed)
	}
	hold, err := a.Acquire(ctx, "w", device, "principal", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Input(ctx, "w", hold.HoldID, "", "after-retirement", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err == nil || err.Error() != "NATIVE_TRANSPORT_NOT_REATTACHED" {
		t.Fatal("retirement enabled native input", err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	manager := &appManagerTest{sourceRoot: filepath.Join(a.Store.Root, "app-sources")}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.AppSources = appsource.New(manager.sourceRoot, exe, "-test.run=TestAuthorityAppSourceProcess", "--")
	a.providers["android"] = manager // Native provider methods now panic if called.
	for index, request := range []providers.AppRequest{{Action: "launch", AppID: "example.app"}, {Action: "uninstall", AppID: "dev.vilox.mobile"}} {
		id := []string{"manage-target", "manage-executor"}[index]
		op, appErr := a.ManageApp(ctx, "", "principal", id, device, request)
		if appErr != nil || op.State != "settled_ok" || op.AppID != request.AppID {
			t.Fatal(op, appErr)
		}
	}
	if manager.calls() != 2 || len(p.closed) != 1 {
		t.Fatal("native setup/closure was replayed", manager.calls(), p.closed)
	}
	current, err = a.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	requireRetiredPreparation(t, current)
}

func TestPreparationRetirementIsIdempotentAndSurvivesRestart(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the previous publication defect with the actual closed record.
	stale := prepared.Device
	stale.Fenced = true
	if err = a.Store.Put(ctx, "device", device, "", stale); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(closed)
	if again, e := a.ClosePreparationResources(ctx, "w", closed.PreparationID); e != nil || !reflect.DeepEqual(closed, again) {
		t.Fatal(again, e)
	}
	current, err := a.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	requireRetiredPreparation(t, current)
	if again, e := a.ClosePreparationResources(ctx, "w", closed.PreparationID); e != nil || !reflect.DeepEqual(closed, again) || len(p.closed) != 1 {
		t.Fatal(again, e, p.closed)
	}
	ev, err := evidence.New(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	fresh := New(a.Store, ev, []providers.Provider{p})
	if err = fresh.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	current, err = fresh.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	requireRetiredPreparation(t, current)
	// Startup also repairs a closed publication without executing cleanup again.
	if err = a.Store.Put(ctx, "device", device, "", stale); err != nil {
		t.Fatal(err)
	}
	if err = fresh.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	current, err = fresh.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	requireRetiredPreparation(t, current)
	var original contracts.PreparationRecord
	if _, err = fresh.Store.Get(ctx, "preparation", closed.PreparationID, &original); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(original)
	if string(before) != string(after) || len(p.closed) != 1 {
		t.Fatal("restart rewrote the record or repeated closure", original, p.closed)
	}
}

func TestPreparationRetirementNeverWithdrawsAnotherOwner(t *testing.T) {
	changes := map[string]func(*testing.T, *Authority, *contracts.PreparationRecord, *contracts.Device){
		"hold-pointer": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			d.HoldID = "active-hold"
		},
		"input-pointer": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			d.ActiveInputID = "active-input"
		},
		"other-workspace-hold": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			d.HoldID = "foreign-hold"
			if err := a.Store.Put(context.Background(), "hold", "foreign-hold", "w2", contracts.Hold{HoldID: "foreign-hold", DeviceID: d.DeviceID, WorkspaceID: "w2", State: "active"}); err != nil {
				t.Fatal(err)
			}
		},
		"unknown-input": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			d.ActiveInputID = "unknown"
			input := contracts.NativeInput{InputID: "unknown", DeviceID: d.DeviceID, StudioState: "dispatching", Settlement: "interrupted", Epoch: d.Epoch, SessionID: d.SessionID}
			if err := a.Store.Put(context.Background(), "input", input.InputID, "w2", input); err != nil {
				t.Fatal(err)
			}
		},
		"keep-fenced": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			r.KeepFenced = true
			r.CandidateDevice.Fenced = true
		},
		"unresolved-resource": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			r.Resources[0].Status = "unresolved"
		},
		"unproved-resource": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			r.Resources[0].ProofRef = ""
		},
		"different-generation": func(t *testing.T, a *Authority, r *contracts.PreparationRecord, d *contracts.Device) {
			d.SessionID = "new-execution"
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			a, p, device := bindingLifecycleFixture(t)
			ctx := context.Background()
			prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			closed, err := a.ClosePreparationResources(ctx, "w", prepared.Device.PreparationID)
			if err != nil {
				t.Fatal(err)
			}
			published := prepared.Device
			published.Fenced = true
			change(t, a, &closed, &published)
			if err = a.Store.Put(ctx, "preparation", closed.PreparationID, "w", closed); err != nil {
				t.Fatal(err)
			}
			if err = a.Store.Put(ctx, "device", device, "", published); err != nil {
				t.Fatal(err)
			}
			recordsBefore, err := a.Store.List(ctx, "input", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.ClosePreparationResources(ctx, "w", closed.PreparationID); err != nil {
				t.Fatal(err)
			}
			current, err := a.Device(ctx, device)
			if err != nil || !reflect.DeepEqual(current, published) || len(p.closed) != 1 {
				t.Fatal("other ownership or unresolved source was withdrawn", current, published, p.closed, err)
			}
			recordsAfter, err := a.Store.List(ctx, "input", "")
			if err != nil || !reflect.DeepEqual(recordsBefore, recordsAfter) {
				t.Fatal("unknown input history changed", recordsBefore, recordsAfter, err)
			}
			fresh := New(a.Store, a.Evidence, []providers.Provider{p})
			if err = fresh.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			current, err = fresh.Device(ctx, device)
			if err != nil || current.PreparationID != published.PreparationID || current.SessionID != published.SessionID || !current.Fenced || current.HoldID != published.HoldID || current.ActiveInputID != published.ActiveInputID {
				t.Fatal("restart withdrew a protected binding", current, err)
			}
		})
	}
}

func TestClosingHistoricalPreparationCannotRetireNewPublication(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	first, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", first.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	second, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", first.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	current, err := a.Device(ctx, device)
	if err != nil || !reflect.DeepEqual(second.Device, current) || len(p.closed) != 1 {
		t.Fatal("historical closure withdrew the replacement", current, err, p.closed)
	}
}
