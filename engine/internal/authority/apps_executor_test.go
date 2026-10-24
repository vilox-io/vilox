package authority

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func executorAppRequest(t *testing.T, p *appManagerTest, action, appID string) providers.AppRequest {
	t.Helper()
	r := providers.AppRequest{Action: action, AppID: appID, URL: "vilox://ready"}
	if action == "install" {
		r.Artifact = filepath.Join(t.TempDir(), "executor.apk")
		if err := os.WriteFile(r.Artifact, []byte("original package"), 0600); err != nil {
			t.Fatal(err)
		}
		// A caller-supplied name must not hide the actual executor package.
		r.AppID = "example.app"
		p.identity = func(context.Context, string) (string, error) { return appID, nil }
	}
	return r
}

func TestIdleExecutorAppManagement(t *testing.T) {
	for _, appID := range []string{"dev.vilox.mobile", "dev.vilox.automation.xctrunner"} {
		for _, action := range []string{"install", "uninstall", "launch", "terminate", "open-url"} {
			t.Run(appID+"/"+action, func(t *testing.T) {
				a, p := appManagement(t)
				op, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", executorAppRequest(t, p, action, appID))
				if err != nil || op.State != "settled_ok" || op.AppID != appID || p.calls() != 1 {
					t.Fatal("idle executor did not use ordinary App management", op, err, p.calls())
				}
				if resources, err := a.Store.LiveRuntimeResources(context.Background()); err != nil || len(resources) != 0 {
					t.Fatal("settled management retained ownership", resources, err)
				}
			})
		}
	}
}

func TestExecutorAppManagementRejectsPublishedBinding(t *testing.T) {
	bindings := []struct {
		name, preparationState string
		bind                   func(*contracts.Device)
	}{
		{name: "completed-preparation", preparationState: "completed"},
		{name: "closed-preparation-still-published", preparationState: "resources_closed"},
		{name: "orphan-controller", bind: func(d *contracts.Device) { d.ControllerBinding = "controller" }},
		{name: "orphan-provider", bind: func(d *contracts.Device) { d.ProviderInstance = "provider" }},
		{name: "orphan-journal", bind: func(d *contracts.Device) { d.JournalInstanceID = "journal" }},
		{name: "orphan-generation", bind: func(d *contracts.Device) { d.ConnectionGeneration = "1" }},
	}
	for _, binding := range bindings {
		for _, action := range []string{"uninstall", "install"} {
			t.Run(binding.name+"/"+action, func(t *testing.T) {
				a, p := appManagement(t)
				ctx := context.Background()
				d := capturedRecoveryDevice(t, a, ctx, "device")
				if binding.preparationState != "" {
					d.PreparationID = "preparation"
					prep := contracts.PreparationRecord{PreparationID: d.PreparationID, DeviceID: d.DeviceID, State: binding.preparationState}
					if err := a.Store.Put(ctx, "preparation", prep.PreparationID, "", prep); err != nil {
						t.Fatal(err)
					}
				} else {
					binding.bind(&d)
				}
				if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
					t.Fatal(err)
				}
				appID := "dev.vilox.automation.xctrunner"
				op, err := a.ManageApp(ctx, "", "principal", "operation", d.DeviceID, executorAppRequest(t, p, action, appID))
				if err != nil || op.State != "rejected_before_effect" || op.ErrorCode != "EXECUTOR_REQUIRES_PREPARATION_LIFECYCLE" || op.AppID != appID || p.calls() != 0 {
					t.Fatal("bound executor reached App execution", op, err, p.calls())
				}
				if _, err := os.Stat(p.sourceRoot); !os.IsNotExist(err) {
					t.Fatal("bound executor created an execution source", err)
				}
				if after := capturedRecoveryDevice(t, a, ctx, d.DeviceID); !reflect.DeepEqual(d, after) {
					t.Fatal("rejection changed the published binding", d, after)
				}
				if binding.preparationState != "" {
					var prep contracts.PreparationRecord
					if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &prep); err != nil || prep.State != binding.preparationState {
						t.Fatal("rejection changed preparation history", prep, err)
					}
				}
			})
		}
	}
}

func TestIdleExecutorAppManagementPreservesBusyAdmission(t *testing.T) {
	for name, busy := range map[string]func(*contracts.Device){
		"hold":  func(d *contracts.Device) { d.HoldID = "existing-hold" },
		"input": func(d *contracts.Device) { d.ActiveInputID = "unknown-input" },
		"fence": func(d *contracts.Device) { d.Fenced = true },
	} {
		t.Run(name, func(t *testing.T) {
			a, p := appManagement(t)
			ctx := context.Background()
			d := capturedRecoveryDevice(t, a, ctx, "device")
			busy(&d)
			if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			if _, err := a.ManageApp(ctx, "", "principal", "operation", d.DeviceID, providers.AppRequest{Action: "uninstall", AppID: "dev.vilox.mobile"}); err == nil || err.Error() != "DEVICE_BUSY" || p.calls() != 0 {
				t.Fatal("busy executor reached App execution", err, p.calls())
			}
			if after := capturedRecoveryDevice(t, a, ctx, d.DeviceID); !reflect.DeepEqual(d, after) {
				t.Fatal("busy admission changed device", d, after)
			}
		})
	}
}

func TestUnknownAppOperationStillBlocksIdleExecutorManagement(t *testing.T) {
	a, p := appManagement(t)
	ctx := context.Background()
	op, err := a.ManageApp(ctx, "", "principal", "unknown", "device", providers.AppRequest{Action: "launch", AppID: "example.app", Module: "unknown"})
	if err != nil || op.State != "unknown" || op.Resolution != "unresolved" || p.calls() != 1 {
		t.Fatal(op, err, p.calls())
	}
	if _, err := a.ManageApp(ctx, "", "principal", "executor", "device", providers.AppRequest{Action: "uninstall", AppID: "dev.vilox.mobile"}); err == nil || err.Error() != "DEVICE_BUSY" || p.calls() != 1 {
		t.Fatal("executor management bypassed an unresolved operation", err, p.calls())
	}
	after, err := a.AppOperation(ctx, "", op.OperationID)
	if err != nil || !reflect.DeepEqual(op, after) {
		t.Fatal("blocked executor management rewrote unknown history", after, err)
	}
}

func TestPreparedExecutorStillAllowsTargetAppManagement(t *testing.T) {
	a, p := appManagement(t)
	completedBindingFixture(t, a, "device", "")
	op, err := a.ManageApp(context.Background(), "", "principal", "target", "device", providers.AppRequest{Action: "launch", AppID: "dev.vilox.demo"})
	if err != nil || op.State != "settled_ok" || p.calls() != 1 {
		t.Fatal("executor binding blocked ordinary target App management", op, err, p.calls())
	}
}
