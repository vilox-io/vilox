package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"errors"
	"reflect"
	"testing"
)

type closureOrderProvider struct {
	*testdevice.Provider
	order      []string
	failRemote bool
}

func (p *closureOrderProvider) ClosePreparationResource(_ context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.Kind == "android_native_process" || resource.Kind == "harmony_native_process" || resource.Kind == "harmony_uitest_process" || resource.Kind == "harmony_uitest_material" {
		return "", errors.New("original USB carrier unavailable")
	}
	p.order = append(p.order, r.PreparationID+":"+resource.Kind)
	return "exact-owned-resource-closed", nil
}
func (p *closureOrderProvider) ClosePreparationResourceVia(_ context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if err := providers.ValidatePreparationCarrier(r, carrier); err != nil {
		return "", err
	}
	if p.failRemote {
		return "", errors.New("remote producer still present")
	}
	p.order = append(p.order, r.PreparationID+":"+resource.Kind+":via:"+carrier.DebugTarget)
	if r.BaseDevice.DebugTarget != "original-usb" {
		return "", errors.New("original owner record was rewritten")
	}
	return "exact-owned-remote-producer-closed", nil
}

func TestPreparationClosesDependencyBeforeRetiringItsOnlyWirelessCarrier(t *testing.T) {
	for _, target := range []struct {
		name, platform string
		remoteKinds    []string
	}{
		{"android", "android", []string{"android_native_process"}},
		{"harmony", "harmony", []string{"harmony_uitest_material", "harmony_uitest_forward", "harmony_uitest_process", "harmony_native_process"}},
	} {
		for _, mode := range []string{"closed", "remote-unresolved", "boot-changed"} {
			t.Run(target.name+"/"+mode, func(t *testing.T) {
				a, p, h := setup(t)
				ctx := context.Background()
				if err := a.Release(ctx, "w", h.HoldID); err != nil {
					t.Fatal(err)
				}
				device, err := a.Device(ctx, h.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				device.Platform = target.platform
				device.PlatformIdentityRef = target.platform + ":hardware"
				device.DebugTarget = "192.0.2.3:5555"
				device.BootIdentity = "real-boot-a"
				device.PreparationID = "wireless"
				device.ProviderInstance = "native-process"
				device.JournalInstanceID = "native-journal"
				device.ControllerBinding = "controller"
				original := device
				original.PreparationID = "native"
				original.DebugTarget = "original-usb"
				makeRecord := func(id, kind string, base, candidate contracts.Device, kinds ...string) contracts.PreparationRecord {
					r := contracts.PreparationRecord{PreparationID: id, WorkspaceID: "w", DeviceID: device.DeviceID, Kind: kind, State: "completed", BaseDevice: base, CandidateDevice: candidate, StudioInstance: "test-instance", BindingProof: map[string]any{}, Parameters: map[string]any{}}
					for _, kind := range kinds {
						providers.AddStep(&r, kind, kind)
						r.Steps[len(r.Steps)-1].State = "completed"
					}
					return r
				}
				parentKinds := append([]string{"private_material", "native_launcher"}, target.remoteKinds...)
				parent := makeRecord("native", "native", original, original, parentKinds...)
				base := original
				base.PreparationID = "wireless"
				current := makeRecord("wireless", "wireless", base, device, "wireless_connection", "native_forward", "native_transport")
				current.Dependencies = []string{parent.PreparationID}
				current.Parameters["sourcePreparationId"] = parent.PreparationID
				current.Parameters["address"] = device.DebugTarget
				current.BindingProof["nativeIdentityVerified"] = true
				if mode == "boot-changed" {
					device.BootIdentity = "real-boot-b"
				}
				if err = a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
					t.Fatal(err)
				}
				for _, r := range []contracts.PreparationRecord{parent, current} {
					if err = a.Store.Put(ctx, "preparation", r.PreparationID, "w", r); err != nil {
						t.Fatal(err)
					}
				}
				tracker := &closureOrderProvider{Provider: p, failRemote: mode == "remote-unresolved"}
				a.providers[target.platform] = tracker
				result, err := a.ClosePreparationResources(ctx, "w", current.PreparationID)
				if mode != "closed" {
					if err == nil || result.State != "needs_attention" || len(tracker.order) != 0 {
						t.Fatal("unresolved dependency lost carrier/credentials", result, tracker.order, err)
					}
					for _, resource := range result.Resources {
						if resource.Status != "pending" {
							t.Fatal("retired live carrier before dependency closure", resource)
						}
					}
					return
				}
				if err != nil || result.State != "resources_closed" {
					t.Fatal(result, err)
				}
				expected := []string{}
				for index := len(parentKinds) - 1; index >= 0; index-- {
					kind := parentKinds[index]
					entry := "native:" + kind
					if kind != "private_material" && kind != "native_launcher" && kind != "harmony_uitest_forward" {
						entry += ":via:192.0.2.3:5555"
					}
					expected = append(expected, entry)
				}
				expected = append(expected, "wireless:native_transport", "wireless:native_forward", "wireless:wireless_connection")
				if !reflect.DeepEqual(tracker.order, expected) {
					t.Fatal(tracker.order, expected)
				}
				var persisted contracts.PreparationRecord
				if _, err = a.Store.Get(ctx, "preparation", parent.PreparationID, &persisted); err != nil || persisted.BaseDevice.DebugTarget != "original-usb" {
					t.Fatal("original owner identity changed", persisted, err)
				}
			})
		}
	}
}
