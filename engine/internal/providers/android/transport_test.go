package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lifecycleDevice() contracts.Device {
	return contracts.Device{DeviceID: "device_expected", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:" + testSerial, DebugTarget: "192.0.2.44:5555", BootIdentity: testBoot}
}
func lifecycleCommand(operation string) contracts.NativeCommand {
	return contracts.NativeCommand{InputID: "input_expected", PayloadHash: strings.Repeat("a", 64), Epoch: "1", ProviderInstance: "runtime_expected", Operation: operation, Params: map[string]any{"app": "dev.vilox.fixture"}}
}
func lifecycleAPK(t *testing.T, app string) string {
	t.Helper()
	sdk := t.TempDir()
	bin := filepath.Join(sdk, "build-tools", "35.0.0")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	tool := "#!/bin/sh\nprintf '%s\\n' \"package: name='" + app + "'\"\n"
	if err := os.WriteFile(filepath.Join(bin, "aapt2"), []byte(tool), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANDROID_HOME", sdk)
	artifact := filepath.Join(sdk, "fixture.apk")
	if err := os.WriteFile(artifact, []byte("isolated frozen APK"), 0600); err != nil {
		t.Fatal(err)
	}
	return artifact
}
func lifecycleTool(t *testing.T, mode string) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	commands, effects, changed, retired := filepath.Join(root, "commands"), filepath.Join(root, "effects"), filepath.Join(root, "changed"), filepath.Join(root, "retired")
	body := "printf '%s\\n' \"$*\" >> " + shellWord(commands) + "\n" +
		"if [ \"$1\" = 'devices' ]; then printf 'List of devices attached\\n192.0.2.44:5555 device product:p model:m transport_id:42\\n'; exit; fi\n" +
		"[ \"$1\" = '-t' ] && [ \"$2\" = '42' ] || exit 11\n" +
		"[ ! -f " + shellWord(retired) + " ] || exit 12\n" +
		"mutate() { printf '%s\\n' \"$*\" >> " + shellWord(effects) + "; touch " + shellWord(changed) + "; }\n" +
		"if [ \"$3\" = 'install' ]; then mutate install; printf 'Performing Streamed Install\\nSuccess\\n'; exit; fi\n" +
		"case \"$4\" in\n" +
		" *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';;\n" +
		" *\"'getprop' 'ro.serialno'\"*) "
	if mode == "wrong hardware" {
		body += "printf 'OTHER_HARDWARE\\n'"
	} else if mode == "changed after effect" {
		body += "if [ -f " + shellWord(changed) + " ]; then printf 'OTHER_HARDWARE\\n'; else printf '" + testSerial + "\\n'; fi"
	} else {
		body += "printf '" + testSerial + "\\n'"
	}
	body += ";;\n *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) "
	if mode == "wrong boot" {
		body += "printf '" + nextBoot + "\\n'"
	} else {
		body += "printf '" + testBoot + "\\n'"
	}
	body += ";;\n *\"'cmd' 'package' 'resolve-activity'\"*) printf 'dev.vilox.fixture/.MainActivity\\n'; "
	if mode == "retired before launch" {
		body += "touch " + shellWord(retired)
	} else {
		body += ":"
	}
	body += ";;\n *\"'am' 'start'\"*) mutate launch; printf 'Status: ok\\n';;\n" +
		" *\"'am' 'force-stop'\"*) mutate terminate;;\n" +
		" *\"'pm' 'clear'\"*) mutate clear; printf 'Success\\n';;\n" +
		" *\"'pm' 'uninstall'\"*) mutate uninstall; printf 'Success\\n';;\n" +
		" *) exit 13;;\nesac\n"
	return androidFakeTool(t, body), commands, effects
}
func TestLifecyclePinsAllMutationsToOneVerifiedTransport(t *testing.T) {
	for _, operation := range []string{"launch", "terminate", "install", "app-data", "reinstall"} {
		t.Run(operation, func(t *testing.T) {
			tool, commands, effects := lifecycleTool(t, "healthy")
			command := lifecycleCommand(operation)
			if operation == "install" || operation == "reinstall" {
				command.Params["artifact"] = lifecycleAPK(t, "dev.vilox.fixture")
			}
			if operation == "app-data" || operation == "reinstall" {
				command.Operation = "reset"
				command.Params["mode"] = operation
			}
			receipt, err := New(tool, nil).Input(context.Background(), lifecycleDevice(), command)
			if err != nil || receipt.Outcome != "native_settled_ok" {
				t.Fatal(receipt, err)
			}
			raw, _ := os.ReadFile(commands)
			if strings.Count(string(raw), "devices -l") != 1 || strings.Contains(string(raw), "-s ") {
				t.Fatal("selected another carrier during lifecycle", string(raw))
			}
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if line != "devices -l" && !strings.HasPrefix(line, "-t 42 ") {
					t.Fatal("unbound command", line)
				}
			}
			mutations, _ := os.ReadFile(effects)
			want := 1
			if operation == "reinstall" {
				want = 2
			}
			if strings.Count(string(mutations), "\n") != want {
				t.Fatal("wrong or replayed mutations", string(mutations))
			}
		})
	}
}
func TestLifecycleRejectsWrongHardwareOrBootBeforeEffect(t *testing.T) {
	for _, mode := range []string{"wrong hardware", "wrong boot"} {
		t.Run(mode, func(t *testing.T) {
			tool, _, effects := lifecycleTool(t, mode)
			r, err := New(tool, nil).Input(context.Background(), lifecycleDevice(), lifecycleCommand("terminate"))
			if err != nil || r.Outcome != "rejected_before_effect" {
				t.Fatal(r, err)
			}
			if raw, _ := os.ReadFile(effects); len(raw) > 0 {
				t.Fatal("mismatched phone mutated", string(raw))
			}
		})
	}
}
func TestLifecyclePostEffectIdentityLossRemainsUnknownAndDoesNotReplay(t *testing.T) {
	tool, _, effects := lifecycleTool(t, "changed after effect")
	r, err := New(tool, nil).Input(context.Background(), lifecycleDevice(), lifecycleCommand("terminate"))
	if err == nil || r.Outcome != "" {
		t.Fatal("lost identity manufactured completion/rejection", r, err)
	}
	if raw, _ := os.ReadFile(effects); string(raw) != "terminate\n" {
		t.Fatal("effect replayed or missing", string(raw))
	}
}
func TestLifecycleRetiredTransportNeverFallsBackToReassignedAddress(t *testing.T) {
	tool, commands, effects := lifecycleTool(t, "retired before launch")
	r, err := New(tool, nil).Input(context.Background(), lifecycleDevice(), lifecycleCommand("launch"))
	if err == nil || r.Outcome != "" {
		t.Fatal(r, err)
	}
	if raw, _ := os.ReadFile(effects); len(raw) > 0 {
		t.Fatal("retired transport emitted input", string(raw))
	}
	raw, _ := os.ReadFile(commands)
	if strings.Contains(string(raw), "-s ") || strings.Count(string(raw), "'am' 'start'") != 1 {
		t.Fatal("native launch retried or carrier replaced", string(raw))
	}
}
func TestResetValidatesReplacementIdentityBeforeUninstall(t *testing.T) {
	tool, commands, effects := lifecycleTool(t, "healthy")
	request := providers.ResetRequest{App: "dev.vilox.fixture", Mode: "reinstall", Artifact: lifecycleAPK(t, "dev.vilox.other")}
	if _, err := New(tool, nil).Reset(context.Background(), lifecycleDevice(), request); err == nil {
		t.Fatal("wrong replacement APK accepted")
	}
	for _, file := range []string{commands, effects} {
		if raw, _ := os.ReadFile(file); len(raw) > 0 {
			t.Fatal("destructive reset started before replacement validation", string(raw))
		}
	}
}
func TestLifecycleInventoryRequiresAnExactUniqueAvailableTransport(t *testing.T) {
	good := "List of devices attached\n192.0.2.44:5555 device model:phone transport_id:42\n"
	if id, err := lifecycleTransportID(good, "192.0.2.44:5555"); err != nil || id != "42" {
		t.Fatal(id, err)
	}
	for _, value := range []string{
		strings.ReplaceAll(good, "device model", "offline model"),
		strings.ReplaceAll(good, "transport_id:42", "transport_id:0"),
		strings.ReplaceAll(good, "transport_id:42", "transport_id:42 transport_id:43"),
		strings.ReplaceAll(good, "transport_id:42", "transport_id:wrong"),
		good + "192.0.2.44:5555 device transport_id:43\n",
		good + "other-serial device transport_id:42\n",
		strings.ReplaceAll(good, "192.0.2.44:5555", "192.0.2.45:5555"),
	} {
		if _, err := lifecycleTransportID(value, "192.0.2.44:5555"); err == nil {
			t.Fatal("ambiguous or disconnected inventory accepted", value)
		}
	}
}
