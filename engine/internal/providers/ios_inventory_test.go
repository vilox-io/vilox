package providers

import (
	"context"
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
		"hardware":   map[string]any{"udid": id, "reality": reality, "marketingName": "iPhone"},
		"connection": map[string]any{"state": connection, "pairingState": pairing, "transportType": transport, "tunnelIPAddressString": ip},
		"software":   map[string]any{"osVersionNumber": map[string]any{"stringValue": "26.1"}},
	}}
}

func coreDeviceTool(t *testing.T, result any) (string, string) {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(map[string]any{"result": result})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "response.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "xcrun")
	script := "#!/bin/sh\ncd -- \"$(dirname -- \"$0\")\" || exit 1\nprintf '%s\\n' \"$@\" > args\ncat response.json\n"
	if err = os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return tool, filepath.Join(dir, "args")
}

func TestIOSInventoryUsesPhysicalHardwareAndActualCarrier(t *testing.T) {
	for _, tc := range []struct{ transport, kind string }{{"wired", "usb"}, {"wireless", "wifi"}, {"unspecified", "platform"}} {
		t.Run(tc.transport, func(t *testing.T) {
			devices := []any{coreDeviceFixture("physical-id", "physical", "connected", "paired", tc.transport, ""), coreDeviceFixture("sim-id", "simulated", "connected", "paired", "wired", ""), coreDeviceFixture("offline-id", "physical", "disconnected", "paired", "wired", "")}
			tool, args := coreDeviceTool(t, map[string]any{"devices": devices})
			found, err := DiscoverIOS(context.Background(), tool)
			if err != nil || len(found) != 1 {
				t.Fatalf("physical inventory: %v, %v", found, err)
			}
			d := found[0]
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
		if _, err := DiscoverIOS(context.Background(), tool); err == nil {
			t.Fatalf("missing current SDK evidence accepted: %+v", result)
		}
	}
	tool, _ := coreDeviceTool(t, map[string]any{"devices": []any{}})
	if devices, err := DiscoverIOS(context.Background(), tool); err != nil || len(devices) != 0 {
		t.Fatalf("explicitly empty inventory must remain valid: %v, %v", devices, err)
	}
	tool, _ = coreDeviceTool(t, map[string]any{"devices": []any{coreDeviceFixture("id", "physical", "connected", "unpaired", "wired", "")}})
	devices, err := DiscoverIOS(context.Background(), tool)
	if err != nil || len(devices) != 1 || devices[0].Presence.Carriers[0].State != "needs_setup" {
		t.Fatalf("unpaired hardware lost its required setup: %v, %v", devices, err)
	}
}

func TestIOSControlRouteIsPinnedToExactSDKHardware(t *testing.T) {
	tool, args := coreDeviceTool(t, coreDeviceFixture("device-id", "physical", "connected", "paired", "wired", "fd1b:c46e:e909::1"))
	endpoint, err := IOSControlEndpoint(context.Background(), tool, "device-id")
	if err != nil || endpoint != "https://[fd1b:c46e:e909::1]:37191" {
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
