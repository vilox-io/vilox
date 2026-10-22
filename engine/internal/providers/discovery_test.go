package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoveryKeepsDebugStatusSeparateFromDeviceModel(t *testing.T) {
	for _, platform := range []string{"android", "harmony"} {
		t.Run(platform, func(t *testing.T) {
			tool := filepath.Join(t.TempDir(), "inventory")
			script := "#!/bin/sh\ncat <<'INVENTORY'\n"
			if platform == "android" {
				script += "List of devices attached\nserial-device device usb:1 model:V2323A transport_id:42\nemulator-5580 device product:atd model:Android_ATD transport_id:43\n"
			} else {
				script += "127.0.0.1:13579 TCP Connected\n"
			}
			script += "INVENTORY\n"
			if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := PlatformProvider{Name: platform, Tool: tool}
			report, err := p.Discover(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if platform == "android" {
				if len(report.Devices) != 2 || report.Devices[0].Model != "V2323A" || report.Devices[1].Model != "Android_ATD" {
					t.Fatal(report.Devices)
				}
			} else if len(report.Devices) != 1 || report.Devices[0].Model != "" {
				t.Fatal("missing model was replaced by a status", report.Devices)
			}
		})
	}
}
