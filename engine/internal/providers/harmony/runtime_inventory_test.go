package harmony

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const capturedSimulatorUDID = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

type simulatorTools struct {
	emulator string
	process  string
	socket   string
	hdc      string
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testTool(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func capturedSimulatorTools(t *testing.T, inventory []byte, processLine string, listeners, targets []byte) simulatorTools {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inventoryPath := write("inventory.json", inventory)
	listenerPath := write("listeners.txt", listeners)
	targetPath := write("targets.txt", targets)
	emulator := testTool(t, fmt.Sprintf(`#!/bin/sh
[ "$1" = "-list" ] && [ "$2" = "-details" ] && [ "$#" = 2 ] || exit 9
cat %s
`, word(inventoryPath)))
	processLine = strings.ReplaceAll(strings.TrimSpace(processLine), "{{UID}}", strconv.Itoa(os.Getuid()))
	processLine = strings.ReplaceAll(processLine, "{{EMULATOR}}", emulator)
	process := testTool(t, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-axww" ] && [ "$2" = "-o" ] && [ "$3" = "uid=,pid=,args=" ]; then
  printf '%%s\n' %s
  exit 0
fi
if [ "$1" = "-ww" ] && [ "$2" = "-p" ] && [ "$3" = "77123" ] && [ "$4" = "-o" ] && [ "$5" = "lstart=,comm=" ]; then
  printf 'Tue Dec  1 02:49:00 2026 %s\n'
  exit 0
fi
exit 9
`, word(processLine), emulator))
	socket := testTool(t, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-nP" ] && [ "$2" = "-a" ] && [ "$3" = "-p" ] && [ "$4" = "77123" ]; then
  cat %s
  exit 0
fi
exit 9
`, word(listenerPath)))
	hdc := testTool(t, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "targets" ] && [ "$3" = "-v" ]; then
  cat %s
  exit 0
fi
if [ "$1" = "-t" ] && [ "$3" = "shell" ]; then
  printf '%%s\n' '%s'
  exit 0
fi
exit 9
`, word(targetPath), capturedSimulatorUDID))
	return simulatorTools{emulator: emulator, process: process, socket: socket, hdc: hdc}
}

func simulatorProvider(tools simulatorTools) *Provider {
	return &Provider{
		PlatformProvider: &providers.PlatformProvider{Name: "harmony", Tool: tools.hdc},
		emulatorTool:     tools.emulator,
		processTool:      tools.process,
		socketTool:       tools.socket,
	}
}

func TestDefaultBootBindsUniqueOwnedLoopbackListener(t *testing.T) {
	tools := capturedSimulatorTools(t, fixture(t, "simulator-inventory-default.json"), string(fixture(t, "simulator-process-default.txt")),
		fixture(t, "simulator-listeners-default.txt"), fixture(t, "hdc-targets-default.txt"))
	p := simulatorProvider(tools)

	inventory, failures, err := p.simulatorInventory(context.Background())
	if err != nil || len(failures) != 0 || len(inventory) != 1 {
		t.Fatalf("default listener inventory was not proven: %v %v %v", inventory, failures, err)
	}
	runtime := inventory["127.0.0.1:5557"]
	if runtime.Name != "vilox" || runtime.UUID != "977bb8e8-0498-402f-8a24-a1330fe524cb" ||
		runtime.Running != "true" || runtime.Port != "5557" || runtime.Architecture != "arm64" ||
		runtime.HostPID != 77123 || runtime.HostStart == "" {
		t.Fatalf("default listener bound the wrong official instance: %+v", runtime)
	}
	simulators, err := p.HarmonySimulatorInventory(context.Background())
	if err != nil || len(simulators) != 1 || simulators["127.0.0.1:5557"].UUID != "977bb8e8-0498-402f-8a24-a1330fe524cb" ||
		simulators["127.0.0.1:5557"].HostPID != 77123 {
		t.Fatalf("sensitive capture process proof was not preserved: %v %v", simulators, err)
	}

	report, err := p.Discover(context.Background())
	if err != nil || len(report.Failures) != 0 || len(report.Devices) != 2 {
		t.Fatalf("default boot was not discovered: %v %v", report, err)
	}
	byTarget := map[string]contracts.Device{}
	for _, device := range report.Devices {
		byTarget[device.DebugTarget] = device
	}
	simulator := byTarget["127.0.0.1:5557"]
	if simulator.Kind != "simulator" || len(simulator.Architectures) != 1 || simulator.Architectures[0] != "arm64" ||
		simulator.PlatformIdentityRef != "harmony:"+capturedSimulatorUDID {
		t.Fatalf("owned listener was not classified as the official simulator: %+v", simulator)
	}
	if unrelated := byTarget["127.0.0.1:5558"]; unrelated.Kind != "unknown" || len(unrelated.Architectures) != 0 ||
		unrelated.PlatformIdentityRef != "harmony:"+capturedSimulatorUDID {
		t.Fatalf("unrelated loopback phone borrowed simulator identity: %+v", unrelated)
	}
	foundKind := false
	for _, kind := range report.CompletedKinds {
		foundKind = foundKind || kind == "simulator"
	}
	if !foundKind {
		t.Fatalf("simulator discovery was not completed: %v", report.CompletedKinds)
	}
}

func TestDefaultBootRejectsMultipleOwnedLoopbackListeners(t *testing.T) {
	listeners := []byte("p77123\nf7\nn127.0.0.1:5557\nTST=LISTEN\nf8\nn127.0.0.1:5558\nTST=LISTEN\n")
	tools := capturedSimulatorTools(t, fixture(t, "simulator-inventory-default.json"), string(fixture(t, "simulator-process-default.txt")), listeners,
		fixture(t, "hdc-targets-default.txt"))

	inventory, failures, err := simulatorProvider(tools).simulatorInventory(context.Background())
	if err != nil || len(inventory) != 0 || len(failures) != 1 || failures[0].Code != "HARMONY_SIMULATOR_PORT_UNAVAILABLE" {
		t.Fatalf("multiple listeners did not fail closed: %v %v %v", inventory, failures, err)
	}
}

func TestDuplicateDefaultListenerIsAmbiguous(t *testing.T) {
	one := map[string]any{"name": "one", "uuid": "11111111-1111-4111-8111-111111111111",
		"isRunning": "true", "hw.hdc.port": "notset", "hw.cpu.arch": "arm64"}
	two := map[string]any{"name": "two", "uuid": "22222222-2222-4222-8222-222222222222",
		"isRunning": "true", "hw.hdc.port": "notset", "hw.cpu.arch": "arm64"}
	inventory, err := json.Marshal([]any{one, two})
	if err != nil {
		t.Fatal(err)
	}
	listeners := []byte("p77123\nf7\nn127.0.0.1:5557\nTST=LISTEN\n")
	tools := capturedSimulatorTools(t, inventory, "{{UID}} 77123 {{EMULATOR}} -start vilox -noWindow", listeners, nil)
	tools.process = testTool(t, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-axww" ] && [ "$2" = "-o" ] && [ "$3" = "uid=,pid=,args=" ]; then
  printf '%%s 77123 %s -start one -noWindow\n' "$(id -u)"
  printf '%%s 77124 %s -start two -noWindow\n' "$(id -u)"
  exit 0
fi
case "$3" in
  77123|77124) printf 'Tue Dec  1 02:49:00 2026 %s\n' %s; exit 0;;
esac
exit 9
`, tools.emulator, tools.emulator, word(tools.emulator), word(tools.emulator)))
	tools.socket = testTool(t, `#!/bin/sh
if [ "$1" = "-nP" ] && [ "$2" = "-a" ] && [ "$3" = "-p" ]; then
  printf 'p%s\nf7\nn127.0.0.1:5557\nTST=LISTEN\n' "$4"
  exit 0
fi
exit 9
`)

	result, failures, err := simulatorProvider(tools).simulatorInventory(context.Background())
	if err != nil || len(result) != 0 || len(failures) != 1 ||
		failures[0].Code != "HARMONY_SIMULATOR_PORT_AMBIGUOUS" || failures[0].DebugTarget != "127.0.0.1:5557" {
		t.Fatalf("duplicate default listeners were not disambiguated: %v %v %v", result, failures, err)
	}
}

func TestExplicitSimulatorPortStillUsesTheOwnedListener(t *testing.T) {
	var inventory []emulatorRuntime
	raw := fixture(t, "simulator-inventory-default.json")
	if err := json.Unmarshal(raw, &inventory); err != nil || len(inventory) != 1 {
		t.Fatal(err)
	}
	inventory[0].Port = "13583"
	explicit, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	listeners := []byte("p77123\nf7\nn127.0.0.1:13583\nTST=LISTEN\n")
	tools := capturedSimulatorTools(t, explicit, "{{UID}} 77123 {{EMULATOR}} -start vilox -hdcPort 13583", listeners,
		[]byte("127.0.0.1:13583 TCP Connected localhost hdc\n"))

	result, failures, err := simulatorProvider(tools).simulatorInventory(context.Background())
	if err != nil || len(failures) != 0 || len(result) != 1 || result["127.0.0.1:13583"].HostPID != 77123 {
		t.Fatalf("explicit port support regressed: %v %v %v", result, failures, err)
	}
}

func TestLiveEmulatorArgumentsAcceptDefaultAndExplicitPorts(t *testing.T) {
	tool := "/Applications/DevEco-Studio.app/Contents/tools/emulator/Emulator"
	instance := emulatorRuntime{Name: "vilox"}
	for _, test := range []struct {
		command string
		port    string
		matched bool
	}{
		{tool + " -start vilox -noWindow", "", true},
		{tool + " -start vilox -noWindow -hdcPort 5557", "5557", true},
		{tool + " -start vilox -hdcPort 13583 -bootmode coldboot", "13583", true},
		{"/bin/echo " + tool + " -start vilox -noWindow", "", false},
		{tool + " -start vilox -hdcPort 13583 -hdcPort 13584", "", false},
		{tool + " -start vilox -hdcPort 70000", "", false},
		{tool + " -start vilox -unknown value", "", false},
		{tool + " -start viloxx -noWindow", "", false},
	} {
		port, matched := liveEmulatorPort(test.command, tool, instance)
		if port != test.port || matched != test.matched {
			t.Fatalf("%q resolved to %q %v", test.command, port, matched)
		}
	}
}

func TestParseHDCTargetsAcceptsOfficialEmptyOutput(t *testing.T) {
	for _, raw := range []string{"[Empty]", "[Empty]\n", "[Empty]\r\thdc", "[Empty]\r\thdc\r\n"} {
		report, local, err := parseHDCTargets([]byte(raw))
		if err != nil || len(report.Devices) != 0 || len(report.Failures) != 0 || len(local) != 0 {
			t.Fatalf("official empty inventory was an error for %q: %v %v %v", raw, report, local, err)
		}
	}
	for _, raw := range []string{"", "[Empty]\r\thdc extra", "target\n"} {
		if _, _, err := parseHDCTargets([]byte(raw)); err == nil {
			t.Fatalf("malformed inventory was accepted: %q", raw)
		}
	}
}

func TestJSONRoundTripKeepsCapturedDefaultFixture(t *testing.T) {
	var instances []emulatorRuntime
	if err := json.Unmarshal(fixture(t, "simulator-inventory-default.json"), &instances); err != nil || len(instances) != 1 {
		t.Fatal(err)
	}
	if instances[0].UUID != "977bb8e8-0498-402f-8a24-a1330fe524cb" || instances[0].Port != "notset" ||
		instances[0].Running != "true" || instances[0].Name != "vilox" {
		t.Fatal(instances[0])
	}
	if _, err := strconv.Atoi(instances[0].Port); err == nil {
		t.Fatal("captured default fixture unexpectedly has a numeric port")
	}
}
