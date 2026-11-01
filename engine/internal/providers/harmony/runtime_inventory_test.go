package harmony

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveEmulatorRequiresExecutableListenerAndUnchangedProcess(t *testing.T) {
	for _, test := range []struct {
		name, executable, listener, secondStart string
		wantError                               bool
	}{
		{"verified CLI runtime", "/Applications/DevEco-Studio.app/Contents/tools/emulator/emulator", "127.0.0.1:13579", "07:41:53", false},
		{"argument spoof", "/bin/sh", "127.0.0.1:13579", "07:41:53", true},
		{"different endpoint", "/Applications/DevEco-Studio.app/Contents/tools/emulator/emulator", "127.0.0.1:13580", "07:41:53", true},
		{"process replaced", "/Applications/DevEco-Studio.app/Contents/tools/emulator/emulator", "127.0.0.1:13579", "07:41:54", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := New("unused-hdc", nil)
			counter := filepath.Join(t.TempDir(), "observed")
			p.processTool = fakeTool(t, fmt.Sprintf(`if [ "$1" = -axww ]; then printf '%d 63662 %s -start Pura 90 -bootmode coldboot -hdcPort 13579\n'; exit; fi
if [ -e '%s' ]; then printf 'Tue Oct 20 %s 2026 %s\n'; else touch '%s'; printf 'Tue Oct 20 07:41:53 2026 %s\n'; fi
`, os.Getuid(), p.emulatorTool, counter, test.secondStart, test.executable, counter, test.executable))
			p.socketTool = fakeTool(t, fmt.Sprintf("printf 'p63662\\nn%s\\nTST=LISTEN\\n'\n", test.listener))
			listed := []emulatorRuntime{{Name: "Pura 90", UUID: emulatorOne, Running: "false", Port: "notset", Architecture: "arm64"}}
			actual, err := p.liveEmulators(context.Background(), listed)
			if test.wantError {
				if err == nil {
					t.Fatal("unverified local runtime classified", actual)
				}
				return
			}
			if err != nil || len(actual) != 1 || actual["127.0.0.1:13579"].UUID != emulatorOne {
				t.Fatal(actual, err)
			}
		})
	}
}

func TestLiveEmulatorArgumentsAndListenerDoNotInferIdentity(t *testing.T) {
	i := emulatorRuntime{Name: "Pura 90"}
	tool := "/Applications/DevEco-Studio.app/Contents/tools/emulator/emulator"
	for _, command := range []string{
		"/bin/echo " + tool + " -start Pura 90 -hdcPort 13579",
		tool + " -start Pura 900 -hdcPort 13579",
		tool + " -start Pura 90 -hdcPort 5555",
		tool + " -start Pura 90 -hdcPort 13579 -hdcPort 13580",
		tool + " -start Pura 90 -hdcPort 13579 -unknown value",
		tool + " -start Pura 90 -bootmode coldboot",
	} {
		if _, ok := liveEmulatorPort(command, tool, i); ok {
			t.Fatal(command)
		}
	}
	for _, raw := range []string{"p63663\nn127.0.0.1:13579\nTST=LISTEN\n", "p63662\nn*:13579\nTST=LISTEN\n", "p63662\nn127.0.0.1:13579\nTST=ESTABLISHED\n", "p63662\nn127.0.0.1:13579\nTST=LISTEN"} {
		if emulatorListener([]byte(raw), "63662", "13579") {
			t.Fatal(raw)
		}
	}
}

func TestLiveEmulatorInstanceRootResolvesTheOfficialNamedDirectory(t *testing.T) {
	tool := "/Applications/DevEco-Studio.app/Contents/tools/emulator/emulator"
	i := emulatorRuntime{Name: "Vilox Final", InstancePath: "/Users/test/Simulator Data/Vilox Final"}
	root, ok := emulatorInstanceRoot(i.Name, i.InstancePath)
	if !ok || filepath.Join(root, i.Name) != i.InstancePath {
		t.Fatal("CLI must append the instance name to its selected root", root)
	}
	for _, selected := range []string{root, i.InstancePath, root + "s", "/Users/other/Simulator Data"} {
		command := tool + " -start " + i.Name + " -instancePath " + selected + " -bootmode coldboot -hdcPort 13582"
		port, matched := liveEmulatorPort(command, tool, i)
		if matched != (selected == root) || matched && port != "13582" {
			t.Fatal("process must resolve the exact inventory directory under SDK name-appending semantics", selected, port, matched)
		}
	}
	for _, path := range []string{"relative/Vilox Final", "/Users/test/Other", root + "/../Simulator Data/Vilox Final", root + "/Vilox Final\n"} {
		if _, ok := emulatorInstanceRoot(i.Name, path); ok {
			t.Fatal("invalid official named directory", path)
		}
	}
}

func emulatorInventoryTool(t *testing.T, inventory any) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "instances.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "emulator")
	if err := os.WriteFile(tool, []byte(`#!/bin/sh
[ "$1" = -list ] && [ "$2" = -details ] && [ "$#" = 2 ] || exit 9
cd -- "$(dirname -- "$0")" || exit 9
cat instances.json
`), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func instance(uuid, running, port, architecture string) map[string]any {
	return map[string]any{"uuid": uuid, "isRunning": running, "hw.hdc.port": port, "hw.cpu.arch": architecture}
}

const emulatorOne = "d906cfe2-9650-4959-9880-2f54faf31b82"
const emulatorTwo = "ae38e370-f51e-43b0-88c4-3287f60d87dc"
const emulatorThree = "300af9fe-158d-445e-bceb-31f5ddc9eb81"

func discoveryTool(t *testing.T, targets string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "targets"), []byte(targets), 0600); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "hdc")
	if err := os.WriteFile(tool, []byte(`#!/bin/sh
cd -- "$(dirname -- "$0")" || exit 9
printf '%s\n' "$*" >> calls
if [ "$1" = list ] && [ "$2" = targets ] && [ "$3" = -v ] && [ "$#" = 3 ]; then cat targets; exit; fi
[ "$1" = -t ] && [ "$3" = shell ] && [ "$4" = "'bm' 'get' '--udid'" ] || exit 9
case "$2" in
 127.0.0.1:10001) printf '`+strings.Repeat("A", 64)+`\n';;
 127.0.0.1:10002) printf '`+strings.Repeat("B", 64)+`\n';;
 127.0.0.1:10003) printf '`+strings.Repeat("C", 64)+`\n';;
 *) printf '`+strings.Repeat("D", 64)+`\n';;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestDiscoveryUsesUniqueRunningOfficialInstanceAndConnectedHDCTarget(t *testing.T) {
	p := New(discoveryTool(t, "127.0.0.1:10001 TCP Connected localhost\n127.0.0.1:10002 TCP Connected localhost\nusb-phone USB Connected localhost\n127.0.0.1:5555 TCP Connected localhost\n"), nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{instance(emulatorOne, "true", "10001", "arm64"), instance(emulatorTwo, "true", "10002", "x86_64")})
	report, err := p.Discover(context.Background())
	if err != nil || len(report.Devices) != 4 || len(report.Failures) != 0 {
		t.Fatal(report, err)
	}
	for _, d := range report.Devices {
		switch d.DebugTarget {
		case "127.0.0.1:10001":
			if d.Kind != "simulator" || len(d.Architectures) != 1 || d.Architectures[0] != "arm64" {
				t.Fatal(d)
			}
		case "127.0.0.1:10002":
			if d.Kind != "simulator" || len(d.Architectures) != 1 || d.Architectures[0] != "x86_64" {
				t.Fatal(d)
			}
		case "usb-phone", "127.0.0.1:5555":
			if d.Kind != "unknown" || len(d.Architectures) != 0 {
				t.Fatal("carrier or loopback inferred runtime kind", d)
			}
		default:
			t.Fatal(d)
		}
		if d.PlatformIdentityRef == "harmony:"+d.DebugTarget {
			t.Fatal("connect key became hardware identity", d)
		}
	}
}

func TestDiscoveryNeverMapsOfflineStoppedOrUnspecifiedPort(t *testing.T) {
	p := New(discoveryTool(t, "127.0.0.1:10001 TCP Offline localhost\n127.0.0.1:10002 TCP Connected localhost\n127.0.0.1:10003 TCP Connected localhost\n"), nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{instance(emulatorOne, "true", "10001", "arm64"), instance(emulatorTwo, "false", "10002", "arm64"), instance(emulatorThree, "true", "notset", "arm64")})
	report, err := p.Discover(context.Background())
	if err != nil || len(report.Devices) != 2 || len(report.Failures) != 2 {
		t.Fatal(report, err)
	}
	for _, d := range report.Devices {
		if d.Kind != "unknown" || len(d.Architectures) != 0 {
			t.Fatal("unconfirmed simulator mapping published", d)
		}
	}
	calls, err := os.ReadFile(filepath.Join(filepath.Dir(p.Tool), "calls"))
	if err != nil || strings.Contains(string(calls), "-t 127.0.0.1:10001") {
		t.Fatal("offline target was probed as connected", string(calls), err)
	}
}

func TestSimulatorInventoryFailureDoesNotHideConnectedHardware(t *testing.T) {
	p := New(discoveryTool(t, "usb-phone USB Connected localhost\n127.0.0.1:5555 TCP Connected localhost\n"), nil)
	p.emulatorTool = filepath.Join(t.TempDir(), "not-installed")
	report, err := p.Discover(context.Background())
	if err != nil || len(report.Devices) != 2 || len(report.Failures) != 1 || report.Failures[0].Kind != "simulator" {
		t.Fatal(report, err)
	}
	for _, kind := range report.CompletedKinds {
		if kind == "simulator" {
			t.Fatal("failed source asserted simulator absence", report)
		}
	}
}

func TestAmbiguousSimulatorPortsDoNotHideIndependentNeighbor(t *testing.T) {
	p := New(discoveryTool(t, "127.0.0.1:10001 TCP Connected localhost\n127.0.0.1:10003 TCP Connected localhost\n"), nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{instance(emulatorOne, "true", "10001", "arm64"), instance(emulatorTwo, "true", "10001", "x86_64"), instance(emulatorThree, "true", "10003", "arm64")})
	report, err := p.Discover(context.Background())
	if err != nil || len(report.Devices) != 2 || len(report.Failures) != 1 {
		t.Fatal(report, err)
	}
	if report.Devices[0].Kind != "unknown" || report.Devices[1].Kind != "simulator" || report.Failures[0].DebugTarget != "127.0.0.1:10001" {
		t.Fatal(report)
	}
}

func TestEmulatorInventoryRejectsMissingAndDuplicateIdentity(t *testing.T) {
	for _, raw := range []string{"null", "{}", "", `[{"uuid":"x","isRunning":true,"hw.hdc.port":"10001"}]`} {
		instances, failures, err := parseEmulatorInventory([]byte(raw))
		if err == nil && (len(instances) != 0 || len(failures) == 0) {
			t.Fatal("unverified instance accepted", raw, instances, failures)
		}
	}
	raw, _ := json.Marshal([]any{instance(emulatorOne, "true", "10001", "arm64"), instance(emulatorOne, "true", "10002", "arm64"), instance(emulatorThree, "true", "10003", "arm64")})
	instances, failures, err := parseEmulatorInventory(raw)
	if err != nil || len(instances) != 1 || len(failures) == 0 || instances["127.0.0.1:10003"].UUID != emulatorThree {
		t.Fatal(instances, failures, err)
	}
}

func TestHDCInventoryRequiresOfficialConnectionColumns(t *testing.T) {
	for _, raw := range []string{"", "usb-phone\n", "usb-phone USB localhost\n", "usb-phone TCP Connected localhost extra\n", "usb-phone TCP Connected localhost hdc extra\n", "usb-phone USB Connected localhost\nusb-phone USB Connected localhost\n"} {
		if report, _, err := parseHDCTargets([]byte(raw)); err == nil {
			t.Fatal("incomplete inventory implied connection", raw, report)
		}
	}
	for _, raw := range []string{"[Empty]\n", "usb-phone USB Offline localhost\n", "usb-phone USB Offline localhost hdc\n"} {
		if report, _, err := parseHDCTargets([]byte(raw)); err != nil || len(report.Devices) != 0 {
			t.Fatal(report, err)
		}
	}
}

func TestSDK26InventoryPreservesConnectedAndUnavailableNeighbors(t *testing.T) {
	raw := "usb-phone USB Offline localhost hdc\n127.0.0.1:10001 TCP Connected localhost hdc\nremote TCP Connected remote-server hdc\n"
	report, local, err := parseHDCTargets([]byte(raw))
	if err != nil || len(report.Devices) != 2 || len(report.Failures) != 1 {
		t.Fatal(report, err)
	}
	if report.Failures[0].DebugTarget != "usb-phone" || report.Failures[0].Code != "HARMONY_TARGET_NOT_CONNECTED" ||
		report.Devices[0].DebugTarget != "127.0.0.1:10001" || !local["127.0.0.1:10001"] || local["remote"] {
		t.Fatal("SDK26 facts were discarded or inferred", report, local)
	}
	p := New(discoveryTool(t, raw), nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{instance(emulatorOne, "true", "10001", "arm64")})
	discovery, err := p.Discover(context.Background())
	if err != nil || len(discovery.Devices) != 2 || discovery.Devices[0].Kind != "simulator" || discovery.Devices[1].Kind != "unknown" {
		t.Fatal("actual discovery did not consume SDK26 inventory", discovery, err)
	}
}

func TestLocalEmulatorDoesNotClassifyRemoteServerLoopbackTarget(t *testing.T) {
	p := New(discoveryTool(t, "127.0.0.1:10001 TCP Connected remote-server\n"), nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{instance(emulatorOne, "true", "10001", "arm64")})
	report, err := p.Discover(context.Background())
	if err != nil || len(report.Devices) != 1 || report.Devices[0].Kind != "unknown" || len(report.Devices[0].Architectures) != 0 {
		t.Fatal("remote server endpoint borrowed local emulator identity", report, err)
	}
}

func TestSlowIdentityProbeDoesNotHideResponsiveNeighbor(t *testing.T) {
	tool := fakeTool(t, `if [ "$1" = list ]; then printf 'slow USB Connected localhost\nneighbor USB Connected localhost\n'; exit; fi
if [ "$2" = slow ]; then exec sleep 10; fi
printf '`+testUDID+`\n'
`)
	p := New(tool, nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	report, err := p.Discover(ctx)
	if err != nil || len(report.Devices) != 1 || report.Devices[0].DebugTarget != "neighbor" || len(report.Failures) != 1 || report.Failures[0].DebugTarget != "slow" {
		t.Fatal("one timeout hid independent identity evidence", report, err)
	}
}
