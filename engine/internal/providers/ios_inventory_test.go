package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixture is the current SDK's properties-only JSON. A deprecated top-level
// device record must never silently become a successful empty inventory.
func coreDeviceFixture(id, reality, connection, pairing, transport, ip string) map[string]any {
	return map[string]any{"properties": map[string]any{
		"hardware":   map[string]any{"udid": id, "reality": reality, "marketingName": "iPhone", "platform": "iOS", "supportedCPUTypes": []any{map[string]any{"type": 16777228, "subtype": 0}}},
		"connection": map[string]any{"state": connection, "pairingState": pairing, "transportType": transport, "tunnelIPAddressString": ip},
		"software":   map[string]any{"osVersionNumber": map[string]any{"stringValue": "26.1"}},
	}}
}

func coreDeviceTool(t *testing.T, result any) (string, string) {
	t.Helper()
	iosMuxInventoryFixture(t, map[string]any{"DeviceList": []any{}})
	dir := t.TempDir()
	data, err := json.Marshal(map[string]any{"result": result})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "response.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "xcrun")
	script := `#!/bin/sh
cd -- "$(dirname -- "$0")" || exit 1
printf '%s\n' "$@" >> args
if [ "$1" = simctl ]; then
 if [ -f fail-simulator ]; then exit 9; fi
 if [ -f simulators.json ]; then cat simulators.json; else printf '{"devices":{}}\n'; fi
else
 if [ -f fail-physical ]; then exit 8; fi
 cat response.json
fi
`
	if err = os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return tool, filepath.Join(dir, "args")
}

func TestIOSDiscoverySeparatesKindFailuresAndPreservesKnownArchitectures(t *testing.T) {
	const uuid = "C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4"
	metadata := coreDeviceFixture(uuid, "simulated", "connected", "paired", "sameMachine", "")
	tool, _ := coreDeviceTool(t, map[string]any{"devices": []any{coreDeviceFixture("phone", "physical", "connected", "paired", "wired", ""), metadata}})
	dir := filepath.Dir(tool)
	raw, _ := json.Marshal(map[string]any{"devices": map[string]any{"com.apple.CoreSimulator.SimRuntime.iOS-27-0": []any{map[string]any{"udid": uuid, "name": "iPhone", "state": "Booted", "isAvailable": true}}}})
	os.WriteFile(filepath.Join(dir, "simulators.json"), raw, 0600)
	result, err := DiscoverIOS(context.Background(), tool)
	if err != nil || len(result.Devices) != 2 || len(result.CompletedKinds) != 2 || len(result.Failures) != 0 {
		t.Fatal(result, err)
	}
	for _, device := range result.Devices {
		if len(device.Architectures) != 1 || device.Architectures[0] != "arm64" {
			t.Fatal("architecture facts lost", device)
		}
		if device.Kind == "simulator" && (device.PlatformIdentityRef != IOSSimulatorPrefix+uuid || device.Presence.Carriers[0].Kind != "local") {
			t.Fatal(device)
		}
	}
	os.WriteFile(filepath.Join(dir, "fail-physical"), nil, 0600)
	result, err = DiscoverIOS(context.Background(), tool)
	if err != nil || len(result.Devices) != 1 || result.Devices[0].Kind != "simulator" || len(result.Devices[0].Architectures) != 0 || len(result.Failures) != 1 || result.Failures[0].Kind != "physical" {
		t.Fatal("failed physical source hid simulator or invented ABI", result, err)
	}
	os.Remove(filepath.Join(dir, "fail-physical"))
	os.WriteFile(filepath.Join(dir, "fail-simulator"), nil, 0600)
	result, err = DiscoverIOS(context.Background(), tool)
	if err != nil || len(result.Devices) != 1 || result.Devices[0].Kind != "physical" || len(result.Failures) != 1 || result.Failures[0].Kind != "simulator" {
		t.Fatal("failed simulator source hid physical target", result, err)
	}
}

func TestIOSNativeRuntimeRequiresActualKindAndSelectedSimulatorIdentity(t *testing.T) {
	expected := contracts.Device{Platform: "ios", Kind: "simulator", PlatformIdentityRef: IOSSimulatorPrefix + "C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4"}
	actual := expected
	if err := VerifyIOSNativeRuntime(expected, actual); err != nil {
		t.Fatal(err)
	}
	actual.Kind = "physical"
	if VerifyIOSNativeRuntime(expected, actual) == nil {
		t.Fatal("physical runtime impersonated simulator")
	}
	actual = expected
	actual.PlatformIdentityRef = IOSSimulatorPrefix + "00000000-0000-0000-0000-000000000000"
	if VerifyIOSNativeRuntime(expected, actual) == nil {
		t.Fatal("wrong simulator accepted")
	}
	expected.Kind = "physical"
	expected.PlatformIdentityRef = "ios:phone"
	actual = contracts.Device{Platform: "ios", Kind: "physical", PlatformIdentityRef: "bootstrap-bound"}
	if err := VerifyIOSNativeRuntime(expected, actual); err != nil {
		t.Fatal(err)
	}
	actual.Platform = "android"
	if VerifyIOSNativeRuntime(expected, actual) == nil {
		t.Fatal("different runtime platform accepted")
	}
	actual.Platform = "ios"
	actual.Kind = "unknown"
	if VerifyIOSNativeRuntime(expected, actual) == nil {
		t.Fatal("unknown environment accepted")
	}
}

func TestIOSInventoryUsesPhysicalHardwareAndActualCarrier(t *testing.T) {
	for _, tc := range []struct{ transport, kind string }{{"wired", "usb"}, {"localNetwork", "wifi"}, {"unspecified", "platform"}} {
		t.Run(tc.transport, func(t *testing.T) {
			devices := []any{coreDeviceFixture("physical-id", "physical", "connected", "paired", tc.transport, ""), coreDeviceFixture("sim-id", "simulated", "connected", "paired", "wired", ""), coreDeviceFixture("offline-id", "physical", "disconnected", "paired", "wired", "")}
			tool, args := coreDeviceTool(t, map[string]any{"devices": devices})
			found, err := DiscoverIOS(context.Background(), tool)
			if err != nil || len(found.Devices) != 1 {
				t.Fatalf("physical inventory: %v, %v", found, err)
			}
			d := found.Devices[0]
			if d.PlatformIdentityRef != "ios:physical-id" || d.DebugTarget != "physical-id" || d.OSVersion != "26.1" || d.Presence.Carriers[0].Kind != tc.kind || d.Readiness["debug"].Status != "unknown" {
				t.Fatalf("invented identity, readiness or carrier: %+v", d)
			}
			command, _ := os.ReadFile(args)
			if !strings.Contains(string(command), "--omit-deprecated-fields-in-json\n") {
				t.Fatal("SDK call did not select the current JSON contract")
			}
		})
	}
}

func TestIOSInventoryDistinguishesMissingEvidenceFromEmpty(t *testing.T) {
	for _, result := range []any{map[string]any{}, map[string]any{"devices": []any{map[string]any{"hardwareProperties": map[string]any{"udid": "old-layout"}}}}, map[string]any{"devices": []any{coreDeviceFixture("id", "physical", "", "paired", "wired", "")}}} {
		tool, _ := coreDeviceTool(t, result)
		if result, err := DiscoverIOS(context.Background(), tool); err != nil || len(result.Failures) == 0 {
			t.Fatalf("missing current SDK evidence accepted: %+v", result)
		}
	}
	tool, _ := coreDeviceTool(t, map[string]any{"devices": []any{}})
	if devices, err := DiscoverIOS(context.Background(), tool); err != nil || len(devices.Devices) != 0 || len(devices.Failures) != 0 {
		t.Fatalf("explicitly empty inventory must remain valid: %v, %v", devices, err)
	}
	tool, _ = coreDeviceTool(t, map[string]any{"devices": []any{coreDeviceFixture("id", "physical", "connected", "unpaired", "wired", "")}})
	devices, err := DiscoverIOS(context.Background(), tool)
	if err != nil || len(devices.Devices) != 1 || devices.Devices[0].Presence.Carriers[0].State != "needs_setup" {
		t.Fatalf("unpaired hardware lost its required setup: %v, %v", devices, err)
	}
}

func TestIOSControlRouteIsPinnedToExactSDKHardware(t *testing.T) {
	tool, args := coreDeviceTool(t, coreDeviceFixture("device-id", "physical", "connected", "paired", "wired", "fd1b:c46e:e909::1"))
	endpoint, err := IOSControlEndpoint(context.Background(), tool, "device-id")
	if err != nil || endpoint != "http://[fd1b:c46e:e909::1]:37191" {
		t.Fatalf("actual SDK tunnel not used: %q, %v", endpoint, err)
	}
	command, _ := os.ReadFile(args)
	if !strings.Contains(string(command), "--device\ndevice-id\n") {
		t.Fatal("route query was not pinned to the selected hardware")
	}
	for _, tc := range []struct{ id, state, pairing, ip string }{
		{"other-device", "connected", "paired", "fd1b:c46e:e909::1"},
		{"device-id", "disconnected", "paired", "fd1b:c46e:e909::1"},
		{"device-id", "connected", "unpaired", "fd1b:c46e:e909::1"},
		{"device-id", "connected", "paired", ""},
		{"device-id", "connected", "paired", "127.0.0.1"},
		{"device-id", "connected", "paired", "::"},
		{"device-id", "connected", "paired", "guessed.local"},
	} {
		tool, _ = coreDeviceTool(t, coreDeviceFixture(tc.id, "physical", tc.state, tc.pairing, "wired", tc.ip))
		if endpoint, err = IOSControlEndpoint(context.Background(), tool, "device-id"); err == nil || endpoint != "" {
			t.Fatalf("unconfirmed SDK route accepted: %+v -> %q, %v", tc, endpoint, err)
		}
	}
}
