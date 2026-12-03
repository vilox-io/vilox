package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"os"
	"path/filepath"
	"testing"
)

func TestIOSWirelessPreparationUsesPairedCoreDeviceRoute(t *testing.T) {
	const udid = "00008110-001A2B3C4D5E6F73"
	tool := filepath.Join(t.TempDir(), "xcrun")
	script := `#!/bin/sh
cat <<'EOF'
{"info":{"outcome":"success"},"result":{"properties":{"hardware":{"udid":"` + udid + `","platform":"iOS","reality":"physical"},"connection":{"state":"connected","pairingState":"paired","transportType":"localNetwork","tunnelIPAddressString":"192.0.2.10"}}}}
EOF
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	provider := &PlatformProvider{Name: "ios", Tool: tool}
	record := contracts.PreparationRecord{
		PreparationID: "prepare_wireless", DeviceID: "device_ios", Kind: "wireless",
		BaseDevice: contracts.Device{
			DeviceID: "device_ios", Platform: "ios", Kind: "physical",
			PlatformIdentityRef: "ios:" + udid, DebugTarget: udid, SessionID: "session_old",
		},
		Parameters:   map[string]any{"address": udid},
		BindingProof: map[string]any{},
	}
	planned, err := provider.planWireless(context.Background(), record)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned.Steps) != 1 || planned.Steps[0].Kind != "wireless_native" {
		t.Fatalf("steps = %#v", planned.Steps)
	}
	if len(planned.Resources) != 1 || planned.Resources[0].Kind != "native_transport" {
		t.Fatalf("resources = %#v", planned.Resources)
	}
}
