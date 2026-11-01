package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDeviceIdentityDistinguishesUnavailableFromDifferentHardware(t *testing.T) {
	for _, tc := range []struct{ name, serialCommand, want string }{
		{"unavailable", "exit 9", "ANDROID_DEBUG_CARRIER_IDENTITY_UNCONFIRMED"},
		{"different", "printf 'another-device\\n'", "ANDROID_DEBUG_CARRIER_IDENTITY_CHANGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "case \"$4\" in *\"'ro.kernel.qemu'\"*) printf '0\\n';; *\"'ro.serialno'\"*) " + tc.serialCommand + ";; *) exit 8;; esac\n"
			p := New(androidFakeTool(t, body), nil)
			d := contracts.Device{Platform: "android", Kind: "physical", PlatformIdentityRef: "android:" + testSerial, DebugTarget: "selected"}
			err := p.verifyDeviceIdentity(context.Background(), d)
			if err == nil || err.Error() != tc.want || !slices.Contains(providers.FailureCodes(err), tc.want) {
				t.Fatal(err, providers.FailureCodes(err))
			}
			if tc.name == "unavailable" && !slices.Contains(providers.FailureCodes(err), "ANDROID_HARDWARE_SERIAL_UNCONFIRMED") {
				t.Fatal("missing identity-read cause", providers.FailureCodes(err))
			}
		})
	}
	p := New(androidFakeTool(t, "exit 9\n"), nil)
	invalid := contracts.Device{Platform: "android", Kind: "physical", PlatformIdentityRef: "android:", DebugTarget: "selected"}
	if err := p.verifyDeviceIdentity(context.Background(), invalid); err == nil || err.Error() != "ANDROID_CANONICAL_DEVICE_REQUIRED" {
		t.Fatal("invalid expected identity was described as a changed carrier", err)
	}
}

func TestDiscoverySeparatesAVDsWithSharedImageSerial(t *testing.T) {
	tool := androidFakeTool(t, `if [ "$1" = devices ]; then
 printf 'List of devices attached\nemulator-5580 device transport_id:1\nemulator-5582 device transport_id:2\n'; exit
fi
case "$3" in
 emu) case "$2" in emulator-5580) printf '/tmp/vilox-a.avd\r\nOK\r\n';; emulator-5582) printf '/tmp/vilox-b.avd\r\nOK\r\n';; *) exit 10;; esac;;
 shell) case "$4" in
 *"'ro.serialno'"*) printf 'EMULATOR37X2X12X0\n';;
 *"'ro.kernel.qemu'"*) printf '1\n';;
 *"'ro.product.cpu.abilist'"*) printf 'arm64-v8a\n';;
 *) exit 11;; esac;;
 *) exit 12;; esac
`)
	report, err := New(tool, nil).Discover(context.Background())
	if err != nil || len(report.Devices) != 2 {
		t.Fatal(report, err)
	}
	want := []string{"android:simulator:/tmp/vilox-a.avd", "android:simulator:/tmp/vilox-b.avd"}
	for i, d := range report.Devices {
		if d.PlatformIdentityRef != want[i] || d.Kind != "simulator" || strings.Contains(d.PlatformIdentityRef, "EMULATOR") {
			t.Fatalf("AVD %d got image/carrier identity: %+v", i, d)
		}
	}
}

func TestAVDPathRequiresOneCompleteCanonicalOfficialResult(t *testing.T) {
	for _, raw := range []string{"/tmp/avd\nOK\n", "/tmp/My AVD\r\nOK\r\n"} {
		if _, err := parseAVDPath([]byte(raw)); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"", "OK\n", "relative.avd\nOK\n", "/\nOK\n", "/tmp/a/../b\nOK\n", "/tmp//a\nOK\n", "/tmp/a/\nOK\n", "/tmp/a\nKO\n", "/tmp/a\n/tmp/b\nOK\n", "/tmp/a\nOK\nOK\n", "/tmp/a\nOK\n\n", "diagnostic\n/tmp/a\nOK\n", "/tmp/a\x00\nOK\n", "/tmp/a\rname\nOK\n"} {
		if _, err := parseAVDPath([]byte(raw)); err == nil {
			t.Fatalf("unconfirmed AVD path accepted: %q", raw)
		}
	}
}

func TestRuntimeKindFailureDoesNotBecomePhysicalOrImageSerialFallback(t *testing.T) {
	for _, mode := range []string{"empty-physical", "zero-physical", "qemu-failed", "qemu-invalid", "avd-failed", "avd-KO", "avd-multiple", "avd-relative"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			log := filepath.Join(root, "commands")
			qemu := "printf '1\\n'"
			avd := "printf '/tmp/a.avd\\nOK\\n'"
			switch mode {
			case "empty-physical":
				qemu = ":"
			case "zero-physical":
				qemu = "printf '0\\n'"
			case "qemu-failed":
				qemu = "exit 9"
			case "qemu-invalid":
				qemu = "printf 'unknown\\n'"
			case "avd-failed":
				avd = "exit 10"
			case "avd-KO":
				avd = "printf 'KO: unknown command\\n'"
			case "avd-multiple":
				avd = "printf '/tmp/a.avd\\n/tmp/b.avd\\nOK\\n'"
			case "avd-relative":
				avd = "printf 'a.avd\\nOK\\n'"
			}
			tool := androidFakeTool(t, "printf '%s\\n' \"$*\" >> "+shellWord(log)+"\ncase \"$3\" in emu) "+avd+";; shell) case \"$4\" in *\"'ro.kernel.qemu'\"*) "+qemu+";; *\"'ro.serialno'\"*) printf '"+testSerial+"\\n';; *) exit 11;; esac;; *) exit 12;; esac\n")
			identity, kind, err := New(tool, nil).runtimeIdentity(context.Background(), "-s", "selected")
			physical := strings.HasSuffix(mode, "physical")
			if physical {
				if err != nil || identity != "android:"+testSerial || kind != "physical" {
					t.Fatal(identity, kind, err)
				}
			} else {
				if err == nil || identity != "" || kind != "" {
					t.Fatal("unconfirmed runtime accepted", identity, kind, err)
				}
				raw, _ := os.ReadFile(log)
				if strings.Contains(string(raw), "ro.serialno") {
					t.Fatal("image serial used after runtime/AVD failure", string(raw))
				}
			}
		})
	}
}

func simulatorTool(t *testing.T) (*Provider, string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	path, boot, log, effects := filepath.Join(root, "avd-path"), filepath.Join(root, "boot"), filepath.Join(root, "commands"), filepath.Join(root, "effects")
	if err := os.WriteFile(path, []byte("/tmp/selected.avd\nOK\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boot, []byte(testBoot), 0600); err != nil {
		t.Fatal(err)
	}
	body := "printf '%s\\n' \"$*\" >> " + shellWord(log) + "\n" +
		"if [ \"$1\" = devices ]; then printf 'List of devices attached\\nemulator-5582 device transport_id:42\\n'; exit; fi\n" +
		"if [ \"$1\" = -t ]; then [ \"$2\" = 42 ] || exit 11; else [ \"$1\" = -s ] && [ \"$2\" = emulator-5582 ] || exit 12; fi\n" +
		"case \"$3\" in get-serialno) [ \"$1\" = -t ] || exit 13; printf 'emulator-5582\\n';;\n" +
		"emu) [ \"$1\" = -s ] && [ \"$4\" = avd ] && [ \"$5\" = path ] || exit 13; cat " + shellWord(path) + ";;\n" +
		"shell) case \"$4\" in *\"'ro.kernel.qemu'\"*) printf '1\\n';; *\"'ro.serialno'\"*) printf 'EMULATOR37X2X12X0\\n';; *\"'/proc/sys/kernel/random/boot_id'\"*) cat " + shellWord(boot) + ";; *\"'get-current-user'\"*) printf '0\\n';; *\"'pm' 'path'\"*) printf 'package:" + testAPKPath + "\\n';; *\"'sha256sum'\"*) printf '" + strings.Repeat("b", 64) + "  " + testAPKPath + "\\n';; *\"'content' 'query'\"*) printf 'Row: 0 deviceId=device_owned, preparationId=prepare_owned, allowedApps=[\"dev.vilox.demo\"], listenHost=127.0.0.1, port=37191, commandScript=/data/local/tmp/vilox-app-command-prepare_owned.sh\\n';; *\"'force-stop'\"*) printf 'stop\\n' >> " + shellWord(effects) + ";; *\"'ps' '-A'\"*) printf 'PID NAME\\n100 adbd\\n';; *) exit 14;; esac;;\n" +
		"reverse) [ \"$4\" = --list ] || exit 15;;\n*) exit 16;; esac\n"
	return New(androidFakeTool(t, body), nil), path, boot, log, effects
}

func simulatorDevice() contracts.Device {
	return contracts.Device{Platform: "android", Kind: "simulator", PlatformIdentityRef: simulatorIdentityPrefix + "/tmp/selected.avd", DebugTarget: "emulator-5582", BootIdentity: testBoot}
}

func TestSimulatorPreparationBootAndCleanupStayOnTheRecordedAVD(t *testing.T) {
	for _, mode := range []string{"same AVD", "another AVD with same boot", "changed boot"} {
		t.Run(mode, func(t *testing.T) {
			p, path, boot, _, effects := simulatorTool(t)
			d := simulatorDevice()
			r, resource, _ := processPreparation()
			r.BaseDevice = d
			r.BindingProof["platformIdentityRef"] = d.PlatformIdentityRef
			r.BindingProof["debugTarget"] = d.DebugTarget
			if mode == "another AVD with same boot" {
				if err := os.WriteFile(path, []byte("/tmp/another.avd\nOK\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "changed boot" {
				if err := os.WriteFile(boot, []byte(nextBoot), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := p.verifyPreparationIdentity(context.Background(), r)
			if (err == nil) != (mode != "another AVD with same boot") {
				t.Fatal("preparation crossed instance/boot", err)
			}
			proof, err := p.closeOwnedNativeProcess(context.Background(), r, d)
			if mode != "another AVD with same boot" {
				if err != nil || proof == "" {
					t.Fatal(proof, err)
				}
			} else {
				if err == nil || proof != "" {
					t.Fatal("cleanup crossed instance/boot", proof, err)
				}
				raw, _ := os.ReadFile(effects)
				if len(raw) > 0 {
					t.Fatal("wrong AVD was stopped")
				}
			}
			if mode == "another AVD with same boot" {
				if _, err := p.Boot(context.Background(), d); err == nil {
					t.Fatal("Boot used another AVD")
				}
				if _, err := p.ClosePreparationResource(context.Background(), r, resource); err == nil {
					t.Fatal("boot recovery used another AVD")
				}
			}
		})
	}
}

func TestSimulatorLifecycleAndProxyPinFullAVDIdentity(t *testing.T) {
	p, path, _, log, effects := simulatorTool(t)
	d := simulatorDevice()
	transport, err := p.pinLifecycleTransport(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := p.PlanProxyRoute(context.Background(), d, "127.0.0.1:28999", 18899)
	if err != nil {
		t.Fatal(err)
	}
	if metadata["identity"] != d.PlatformIdentityRef || metadata["serial"] != "" {
		t.Fatal("proxy collapsed AVD to image serial", metadata)
	}
	route := proxyroute.Route{PlatformIdentityRef: d.PlatformIdentityRef, HostAddress: "127.0.0.1:28999", ProxyAddress: "127.0.0.1:18899", Metadata: metadata}
	if _, _, _, err := p.proxyTransport(context.Background(), proxyroute.HostBinding(route)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("/tmp/another.avd\nOK\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := transport.verify(context.Background()); err == nil {
		t.Fatal("pinned transport crossed AVDs")
	}
	if _, _, _, err := p.proxyTransport(context.Background(), proxyroute.HostBinding(route)); err == nil {
		t.Fatal("proxy crossed AVDs")
	}
	if _, err := p.pinLifecycleTransport(context.Background(), d); err == nil {
		t.Fatal("platform operation could select another AVD")
	}
	if raw, _ := os.ReadFile(effects); len(raw) > 0 {
		t.Fatal("another AVD mutated", string(raw))
	}
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "ro.serialno") {
		t.Fatal("simulator identity used shared image serial", string(raw))
	}
	d.PlatformIdentityRef = "android:EMULATOR37X2X12X0"
	if _, err := p.pinLifecycleTransport(context.Background(), d); err == nil {
		t.Fatal("old simulator identity silently reused")
	}
}
