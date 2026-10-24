package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testSerial = "ANDROID123456"
const testBoot = "694229a4-f7cb-4da6-a088-ec698982d232"
const nextBoot = "654b2e40-d280-4cca-834e-bb9e10fef003"
const testAPKPath = "/data/app/~~frozen/dev.vilox.mobile-123/base.apk"

func androidFakeTool(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func processPreparation() (contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) {
	base := contracts.Device{DeviceID: "device_owned", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:" + testSerial, DebugTarget: "192.0.2.22:5555"}
	prepared := base
	prepared.SessionID = "session_owned"
	prepared.BootIdentity, prepared.PreparationID = testBoot, "prepare_owned"
	carrier := prepared
	carrier.DebugTarget, carrier.PreparationID, carrier.ConnectionGeneration = "192.0.2.22:5555", "prepare_wireless", "2"
	r := contracts.PreparationRecord{
		PreparationID: "prepare_owned", DeviceID: base.DeviceID, BaseDevice: base, CandidateDevice: prepared,
		Parameters:   map[string]any{"artifactHash": strings.Repeat("b", 64), "artifactSignerSha256": strings.Repeat("c", 64), "allowedApps": []string{"dev.vilox.demo"}},
		BindingProof: map[string]any{"platformIdentityRef": "android:" + testSerial, "androidInstallBootIdentity": testBoot, "androidTransportId": "42", "debugTarget": base.DebugTarget, "androidUserId": "0", "installSessionId": "42", "installCommitReceipt": "package-session-commit:42:fixture-receipt"},
		Steps:        []contracts.PreparationStep{{Kind: "install_commit", State: "completed"}},
	}
	resource := contracts.ResourceClosure{ResourceID: "prepare_owned:android_native_process", OwnerID: r.PreparationID, DeviceID: r.DeviceID, Kind: "android_native_process", Critical: true, Status: "pending"}
	return r, resource, carrier
}

func processTool(t *testing.T, serial, boot, processes, installedHash string, changeAfterStop bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	log, stopped := filepath.Join(root, "commands"), filepath.Join(root, "stopped")
	change := ""
	if changeAfterStop {
		change = "if [ -f " + shellWord(stopped) + " ]; then printf '" + nextBoot + "\\n'; exit; fi\n"
	}
	body := "printf '%s\\n' \"$*\" >> " + shellWord(log) + "\n" +
		"[ \"$1\" = '-t' ] && [ \"$2\" = '42' ] || exit 12\n" +
		"case \"$4\" in\n" +
		" *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';;\n" +
		" *\"'getprop' 'ro.serialno'\"*) printf '" + serial + "\\n';;\n" +
		" *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) " + change + "printf '" + boot + "\\n';;\n" +
		" *\"'am' 'get-current-user'\"*) printf '0\\n';;\n" +
		" *\"'content' 'query'\"*) printf 'Row: 0 deviceId=device_owned, preparationId=prepare_owned, allowedApps=[\"dev.vilox.demo\"], listenHost=127.0.0.1, port=37191, commandScript=/data/local/tmp/vilox-app-command-prepare_owned.sh\\n';;\n" +
		" *\"'pm' 'path' '--user' '0' 'dev.vilox.mobile'\"*) printf 'package:" + testAPKPath + "\\n';;\n" +
		" *\"'sha256sum'\"*) printf '" + installedHash + "  " + testAPKPath + "\\n';;\n" +
		" *\"'am' 'force-stop' '--user' '0' 'dev.vilox.mobile'\"*) touch " + shellWord(stopped) + ";;\n" +
		" *\"'ps' '-A' '-o' 'PID,NAME'\"*) printf 'PID NAME\\n" + processes + "';;\n" +
		" *) exit 13;;\nesac\n"
	return androidFakeTool(t, body), log
}

func TestAndroidNativeProcessClosureUsesPinnedCarrierWithoutRewritingOwners(t *testing.T) {
	r, resource, carrier := processPreparation()
	tool, log := processTool(t, testSerial, testBoot, "100 adbd\\n258 [virtual_voice p]\\n328 [RDR ISP]\\n", strings.Repeat("b", 64), false)
	before, _ := json.Marshal(r)
	proof, err := New(tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier)
	if err != nil || proof != "owned-android-mobile-process-closed:prepare_owned" {
		t.Fatal(proof, err)
	}
	after, _ := json.Marshal(r)
	if string(before) != string(after) || r.BaseDevice.DebugTarget != "192.0.2.22:5555" || resource.Status != "pending" {
		t.Fatal("carrier closure rewrote original preparation/resource")
	}
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "-s ") || strings.Count(string(raw), "'force-stop'") != 1 {
		t.Fatal("wrong or repeated remote stop", string(raw))
	}
}

func TestAndroidCarrierCannotRetireLocalLauncher(t *testing.T) {
	r, resource, carrier := processPreparation()
	resource.Kind = "native_launcher"
	if _, err := New("not-invoked", nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier); err == nil || err.Error() != "PREPARATION_RESOURCE_CARRIER_UNSUPPORTED" {
		t.Fatal("remote closure retired a local producer", err)
	}
}

func TestAndroidRequiresExplicitCarrierRatherThanInferringFromHardware(t *testing.T) {
	r, resource, _ := processPreparation()
	r.BaseDevice.DebugTarget = ""
	if _, err := New("not-invoked", nil).ClosePreparationResource(context.Background(), r, resource); err == nil {
		t.Fatal("missing carrier was inferred from canonical hardware")
	}
}

func TestAndroidDiscoveryCanonicalHardwareAcrossUSBAndTCP(t *testing.T) {
	tool := androidFakeTool(t, "if [ \"$1\" = devices ]; then printf 'List of devices attached\\nusb-carrier device\\n192.0.2.22:5555 device\\n'; elif [ \"$4\" = \"'getprop' 'ro.kernel.qemu'\" ]; then printf '0\\n'; else printf '"+testSerial+"\\n'; fi\n")
	devices, err := New(tool, nil).Discover(context.Background())
	if err != nil || len(devices.Devices) != 2 {
		t.Fatal(err, len(devices.Devices))
	}
	if devices.Devices[0].PlatformIdentityRef != "android:"+testSerial || devices.Devices[1].PlatformIdentityRef != devices.Devices[0].PlatformIdentityRef || devices.Devices[0].DebugTarget != "usb-carrier" || devices.Devices[1].DebugTarget != "192.0.2.22:5555" {
		t.Fatal("carrier was used as hardware identity", devices)
	}
	tool = androidFakeTool(t, "if [ \"$1\" = devices ]; then printf 'List of devices attached\\nusb-carrier device\\n'; else printf 'unknown\\n'; fi\n")
	if devices, err = New(tool, nil).Discover(context.Background()); err != nil || len(devices.Devices) != 0 || len(devices.Failures) != 1 {
		t.Fatal("unconfirmed hardware got a carrier-derived identity")
	}
}

func TestAndroidPreparationDeclaresRemoteProducerAndRequiresVerifiedAPKSigner(t *testing.T) {
	for _, signed := range []bool{true, false} {
		t.Run(map[bool]string{true: "signed", false: "unsigned"}[signed], func(t *testing.T) {
			sdk := t.TempDir()
			bin := filepath.Join(sdk, "build-tools", "99.0.0")
			if err := os.MkdirAll(bin, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "aapt2"), []byte("#!/bin/sh\nprintf \"package: name='dev.vilox.mobile'\\n\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			signer := "#!/bin/sh\nprintf 'Signer #1 certificate SHA-256 digest: " + strings.Repeat("c", 64) + "\\n'\n"
			if !signed {
				signer = "#!/bin/sh\nexit 1\n"
			}
			if err := os.WriteFile(filepath.Join(bin, "apksigner"), []byte(signer), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANDROID_HOME", sdk)
			artifact := filepath.Join(t.TempDir(), "mobile.apk")
			if err := os.WriteFile(artifact, []byte("isolated fake APK for official-tool invocation tests"), 0600); err != nil {
				t.Fatal(err)
			}
			tool := androidFakeTool(t, "if [ \"$1\" = devices ]; then printf 'List of devices attached\\n192.0.2.22:5555 device transport_id:42\\n'; exit; fi\n[ \"$1\" = -t ] && [ \"$2\" = 42 ] || exit 8\nif [ \"$3\" = get-state ]; then printf 'device\\n'; exit; fi\ncase \"$4\" in *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';; *\"'getprop'\"*) printf '"+testSerial+"\\n';; *\"'cat'\"*) printf '"+testBoot+"\\n';; *\"'get-current-user'\"*) printf '0\\n';; *\"'pm' 'path'\"*) exit 1;; *) exit 9;; esac\n")
			r, _, _ := processPreparation()
			r.Parameters, r.BindingProof, r.Steps = map[string]any{}, map[string]any{}, []contracts.PreparationStep{}
			registry := &providers.AgentRegistry{Workspace: func(context.Context, string) (contracts.Workspace, error) {
				return contracts.Workspace{Apps: map[string]string{"android": "dev.vilox.fixture"}}, nil
			}}
			plan, err := New(tool, registry).PlanPreparation(context.Background(), r, providers.Preparation{Artifact: artifact, WorkspaceID: "workspace_fixture"})
			if !signed {
				if err == nil || len(plan.Steps) != 0 {
					t.Fatal("unsigned APK planned a device mutation", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			found := 0
			for _, resource := range plan.Resources {
				if resource.Kind == "android_native_process" {
					found++
					if !resource.Critical || resource.Status != "pending" || resource.OwnerID != r.PreparationID {
						t.Fatal("remote producer not owned before launch", resource)
					}
				}
			}
			if found != 1 || providers.Parameter(plan, "artifactSignerSha256") != strings.Repeat("c", 64) {
				t.Fatal("signed hardware producer plan incomplete")
			}
		})
	}
}
