package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Isolated command process: no ADB server or attached device is contacted.
func proxyADB(t *testing.T, deletion string) (*Provider, string, string, string) {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "mapping")
	log := filepath.Join(root, "commands")
	boot := filepath.Join(root, "boot")
	serial := filepath.Join(root, "serial")
	if deletion == "" {
		deletion = "awk '$2 != \"tcp:18899\"' " + shellWord(state) + " > " + shellWord(state+".next") + "; mv " + shellWord(state+".next") + " " + shellWord(state) + "; exit 1"
	}
	if err := os.WriteFile(boot, []byte(testBoot), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(serial, []byte(testSerial), 0600); err != nil {
		t.Fatal(err)
	}
	body := "printf '%s\\n' \"$*\" >> " + shellWord(log) + "\n" +
		"if [ \"$1\" = devices ]; then printf 'List of devices attached\\nusb-selected device transport_id:7\\nneighbor device transport_id:8\\n'; exit; fi\n" +
		"[ \"$1\" = -t ] && [ \"$2\" = 7 ] || exit 30\n" +
		"case \"$3\" in\n shell) case \"$4\" in *\"'ro.serialno'\"*) cat " + shellWord(serial) + ";; *\"'/proc/sys/kernel/random/boot_id'\"*) cat " + shellWord(boot) + ";; *) exit 31;; esac;;\n" +
		"reverse) case \"$4\" in --list) if [ -f " + shellWord(state) + " ]; then cat " + shellWord(state) + "; fi; " +
		"for identity in boot serial; do [ ! -f " + shellWord(root) + "/after-$identity ] || cp " + shellWord(root) + "/after-$identity " + shellWord(root) + "/$identity; done;;\n" +
		"--no-rebind) [ \"$5\" = tcp:18899 ] && [ \"$6\" = tcp:28999 ] || exit 32; printf 'UsbFfs tcp:18899 tcp:28999\\n' > " + shellWord(state) + ";;\n" +
		"--remove) [ \"$5\" = tcp:18899 ] || exit 33; " + deletion + ";; *) exit 34;; esac;;\n *) exit 35;; esac\n"
	return New(androidFakeTool(t, body), nil), state, log, boot
}
func adbRoute(t *testing.T, p *Provider) proxyroute.Route {
	t.Helper()
	d := contracts.Device{DeviceID: "selected", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:" + testSerial, DebugTarget: "usb-selected"}
	metadata, err := p.PlanProxyRoute(context.Background(), d, "127.0.0.1:28999", 18899)
	if err != nil {
		t.Fatal(err)
	}
	if metadata["boot"] != testBoot {
		t.Fatal("actual boot was not pinned", metadata)
	}
	return proxyroute.Route{RouteID: "route", DeviceID: d.DeviceID, Platform: "android", PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget, Kind: "reverse", HostAddress: "127.0.0.1:28999", ProxyAddress: "127.0.0.1:18899", Metadata: metadata}
}
func TestProxyReversePinsBootAndTransportThenProvesRemoval(t *testing.T) {
	p, _, log, _ := proxyADB(t, "")
	route := adbRoute(t, p)
	if proof, err := p.OpenProxyRoute(context.Background(), route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	if err := p.VerifyProxyRoute(context.Background(), route); err != nil {
		t.Fatal(err)
	}
	// A lost remove response may be settled only by fresh absence + identity.
	if proof, err := p.CloseProxyRoute(context.Background(), route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	commands, _ := os.ReadFile(log)
	if strings.Count(string(commands), "reverse --no-rebind") != 1 || strings.Count(string(commands), "reverse --remove") != 1 || strings.Contains(string(commands), "-s ") || strings.Contains(string(commands), "neighbor ") || strings.Contains(string(commands), "remove-all") {
		t.Fatal(string(commands))
	}
	if err := p.VerifyProxyRoute(context.Background(), route); err == nil {
		t.Fatal("absent mapping returned as ready")
	}
}
func TestProxyReverseRefusesMappingReplacementAndRebootWithoutDeleting(t *testing.T) {
	for _, which := range []string{"mapping changed", "boot changed", "deletion unresolved"} {
		t.Run(which, func(t *testing.T) {
			p, state, log, boot := proxyADB(t, "exit 0")
			route := adbRoute(t, p)
			if _, err := p.OpenProxyRoute(context.Background(), route); err != nil {
				t.Fatal(err)
			}
			switch which {
			case "mapping changed":
				if err := os.WriteFile(state, []byte("UsbFfs tcp:18899 tcp:29999\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "boot changed":
				if err := os.WriteFile(boot, []byte(nextBoot), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if proof, err := p.CloseProxyRoute(context.Background(), route); err == nil || proof != "" {
				t.Fatal("unproved mapping removed", proof, err)
			}
			commands, _ := os.ReadFile(log)
			want := 0
			if which == "deletion unresolved" {
				want = 1
			}
			if strings.Count(string(commands), "reverse --remove") != want {
				t.Fatal("wrong deletion count", string(commands))
			}
		})
	}
}

func TestProxyAbsenceInspectionIsReadOnlyAndPinsBothIdentityReads(t *testing.T) {
	for _, which := range []string{"absent", "neighbor only", "present", "replaced", "duplicate", "malformed", "bounded inventory", "boot changed", "hardware changed", "transport missing", "boot changes during inventory", "hardware changes during inventory"} {
		t.Run(which, func(t *testing.T) {
			p, state, log, boot := proxyADB(t, "")
			route := adbRoute(t, p)
			root := filepath.Dir(boot)
			inventory := ""
			switch which {
			case "neighbor only":
				inventory = "UsbFfs tcp:19999 tcp:29999\n"
			case "present":
				inventory = "UsbFfs tcp:18899 tcp:28999\n"
			case "replaced":
				inventory = "UsbFfs tcp:18899 tcp:29999\n"
			case "duplicate":
				inventory = "UsbFfs tcp:18899 tcp:28999\nUsbFfs tcp:18899 tcp:28999\n"
			case "malformed":
				inventory = "UsbFfs tcp:18899\n"
			case "bounded inventory":
				// The retained 4 MiB prefix is a complete, parseable neighbor row.
				// The original mapping exists only beyond Run's output boundary.
				ending := " tcp:19999 tcp:29999\n"
				inventory = strings.Repeat("x", (4<<20)-len(ending)) + ending + "UsbFfs tcp:18899 tcp:28999\n"
			case "boot changed":
				if err := os.WriteFile(boot, []byte(nextBoot), 0600); err != nil {
					t.Fatal(err)
				}
			case "hardware changed":
				if err := os.WriteFile(filepath.Join(root, "serial"), []byte("neighbor"), 0600); err != nil {
					t.Fatal(err)
				}
			case "transport missing":
				route.Metadata["transportId"] = "8"
			case "boot changes during inventory":
				if err := os.WriteFile(filepath.Join(root, "after-boot"), []byte(nextBoot), 0600); err != nil {
					t.Fatal(err)
				}
			case "hardware changes during inventory":
				if err := os.WriteFile(filepath.Join(root, "after-serial"), []byte("neighbor"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(state, []byte(inventory), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(log, nil, 0600); err != nil {
				t.Fatal(err)
			}
			proof, err := p.ConfirmProxyRouteAbsent(context.Background(), route)
			wantClosed := which == "absent" || which == "neighbor only"
			if wantClosed && (err != nil || proof == "") || !wantClosed && (err == nil || proof != "") {
				t.Fatal("incorrect absence claim", proof, err)
			}
			commands, readErr := os.ReadFile(log)
			remaining, stateErr := os.ReadFile(state)
			if readErr != nil || stateErr != nil || string(remaining) != inventory || strings.Contains(string(commands), "--remove") || strings.Contains(string(commands), "--no-rebind") || strings.Contains(string(commands), "devices") || strings.Contains(string(commands), "-s ") {
				t.Fatal("inspection mutated or repinned carrier", string(commands), string(remaining), readErr, stateErr)
			}
			if wantClosed {
				before, after, found := strings.Cut(string(commands), "-t 7 reverse --list\n")
				if !found || !strings.Contains(before, "ro.serialno") || !strings.Contains(before, "/proc/sys/kernel/random/boot_id") || !strings.Contains(after, "ro.serialno") || !strings.Contains(after, "/proc/sys/kernel/random/boot_id") {
					t.Fatal("absence was not bracketed by hardware and boot", string(commands))
				}
			}
		})
	}
}

func TestProxyCurrentOwnerRemovalPreservesNeighbor(t *testing.T) {
	p, state, _, _ := proxyADB(t, "")
	route := adbRoute(t, p)
	neighbor := "UsbFfs tcp:19999 tcp:29999\n"
	if err := os.WriteFile(state, []byte("UsbFfs tcp:18899 tcp:28999\n"+neighbor), 0600); err != nil {
		t.Fatal(err)
	}
	if proof, err := p.CloseProxyRoute(context.Background(), route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	remaining, err := os.ReadFile(state)
	if err != nil || string(remaining) != neighbor {
		t.Fatal("neighbor mapping changed", string(remaining), err)
	}
}
