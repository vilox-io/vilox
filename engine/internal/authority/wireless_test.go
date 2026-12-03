package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/ios"
	"os"
	"path/filepath"
	"testing"
)

func wirelessDeviceTool(t *testing.T, output string) string {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "xcrun")
	script := "#!/bin/sh\ncat <<'EOF'\n" + output + "\nEOF\n"
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestIOSWirelessAutoSelectionUsesPairedLocalNetworkHardware(t *testing.T) {
	const (
		udid       = "00008110-001A2B3C4D5E6F70"
		usbID      = "11111111-1111-1111-1111-111111111111"
		wirelessID = "22222222-2222-2222-2222-222222222222"
		otherID    = "33333333-3333-3333-3333-333333333333"
	)
	tool := wirelessDeviceTool(t, `{"info":{"outcome":"success"},"result":{"devices":[
		{"identifier":"`+usbID+`","properties":{"hardware":{"udid":"`+udid+`","platform":"iOS","reality":"physical"},"connection":{"state":"connected","pairingState":"paired","transportType":"wired"},"state":{"name":"Same iPhone USB"}}},
		{"identifier":"`+wirelessID+`","properties":{"hardware":{"udid":"`+udid+`","platform":"iOS","reality":"physical"},"connection":{"state":"connected","pairingState":"paired","transportType":"localNetwork"},"state":{"name":"Same iPhone Wi-Fi"}}},
		{"identifier":"`+otherID+`","properties":{"hardware":{"udid":"00008110-001A2B3C4D5E6F71","platform":"iOS","reality":"physical"},"connection":{"state":"connected","pairingState":"paired","transportType":"localNetwork"},"state":{"name":"Other iPhone"}}}
	]}}`)
	provider := ios.New(tool, nil)
	discovery, err := provider.DiscoverWireless(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	current := contracts.Device{
		DeviceID: "device_ios", Platform: "ios", Kind: "physical",
		PlatformIdentityRef: "ios:" + udid, DebugTarget: udid,
	}
	selected, err := selectIOSWirelessCandidate(current, discovery)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Target != wirelessID {
		t.Fatalf("selected target = %q, want %q", selected.Target, wirelessID)
	}
	if selected.Transport != "network" || selected.PairingState != "paired" || selected.HardwareID != udid {
		t.Fatalf("selected candidate = %#v", selected)
	}
}

func TestIOSWirelessAutoSelectionRequiresCurrentPairedNetworkCarrier(t *testing.T) {
	const (
		udid  = "00008110-001A2B3C4D5E6F72"
		usbID = "44444444-4444-4444-4444-444444444444"
	)
	tool := wirelessDeviceTool(t, `{"info":{"outcome":"success"},"result":{"devices":[
		{"identifier":"`+usbID+`","properties":{"hardware":{"udid":"`+udid+`","platform":"iOS","reality":"physical"},"connection":{"state":"connected","pairingState":"paired","transportType":"wired"},"state":{"name":"Same iPhone USB"}}}
	]}}`)
	provider := ios.New(tool, nil)
	discovery, err := provider.DiscoverWireless(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	current := contracts.Device{
		DeviceID: "device_ios", Platform: "ios", Kind: "physical",
		PlatformIdentityRef: "ios:" + udid, DebugTarget: udid,
	}
	if _, err = selectIOSWirelessCandidate(current, discovery); err == nil || err.Error() != "WIRELESS_DEVICE_NOT_FOUND" {
		t.Fatalf("selection error = %v, want WIRELESS_DEVICE_NOT_FOUND", err)
	}
}

type iosWirelessAuthorityProvider struct {
	*providers.PlatformProvider
	discovery contracts.WirelessDiscovery
	report    providers.Discovery
	connected string
}

func (p *iosWirelessAuthorityProvider) DiscoverWireless(context.Context) (contracts.WirelessDiscovery, error) {
	return p.discovery, nil
}

func (p *iosWirelessAuthorityProvider) ConnectWirelessDebug(_ context.Context, target string) (providers.WirelessDebugConnection, error) {
	p.connected = target
	return providers.WirelessDebugConnection{Discovery: p.report, Identity: "ios:" + p.discovery.Candidates[0].HardwareID}, nil
}

func TestConnectWirelessIOSAutoSelectsCurrentCoreDevice(t *testing.T) {
	const (
		udid       = "00008110-001A2B3C4D5E6F74"
		usbID      = "55555555-5555-5555-5555-555555555555"
		wirelessID = "66666666-6666-6666-6666-666666666666"
	)
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	current := contracts.Device{
		DeviceID: "device_ios", Platform: "ios", Kind: "physical", Epoch: "1",
		PlatformIdentityRef: "ios:" + udid, DebugTarget: udid,
		Presence: contracts.DevicePresence{Status: "present", Carriers: []contracts.DeviceCarrier{{DebugTarget: udid, Kind: "usb", State: "available"}}},
	}
	putTestDocument(t, db, "device", current.DeviceID, "", current)
	observed := current
	observed.Presence = contracts.DevicePresence{
		Status: "present", CheckedAt: current.Presence.CheckedAt,
		Basis:    "Apple 当前执行连接：无线。",
		Carriers: []contracts.DeviceCarrier{{DebugTarget: udid, Kind: "wifi", State: "available"}},
	}
	provider := &iosWirelessAuthorityProvider{
		PlatformProvider: &providers.PlatformProvider{Name: "ios"},
		discovery: contracts.WirelessDiscovery{Platform: "ios", Candidates: []contracts.WirelessCandidate{
			{Name: "USB", Kind: "device", Target: usbID, HardwareID: udid, Transport: "usb", PairingState: "paired", ConnectionState: "connected"},
			{Name: "Wi-Fi", Kind: "device", Target: wirelessID, HardwareID: udid, Transport: "network", PairingState: "paired", ConnectionState: "connected"},
		}},
		report: providers.Discovery{Devices: []contracts.Device{observed}},
	}
	a.providers["ios"] = provider
	device, err := a.ConnectWireless(ctx, "workspace_test", current.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if provider.connected != wirelessID {
		t.Fatalf("connected target = %q, want %q", provider.connected, wirelessID)
	}
	if device.DebugTarget != udid || device.PreparationID != "" {
		t.Fatalf("device = %#v", device)
	}
}
