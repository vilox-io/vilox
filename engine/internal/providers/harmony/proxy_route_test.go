package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const proxyTestBoot = "694229a4-f7cb-4da6-a088-ec698982d232"

func proxyHDC(t *testing.T, deletion string) (*Provider, string, string, string) {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "mapping")
	log := filepath.Join(root, "commands")
	boot := filepath.Join(root, "boot")
	udid := filepath.Join(root, "udid")
	if err := os.WriteFile(boot, []byte(proxyTestBoot), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(udid, []byte(testUDID), 0600); err != nil {
		t.Fatal(err)
	}
	if deletion == "" {
		deletion = "awk '!($1 == \"selected\" && $2 == \"tcp:18899\" && $3 == \"tcp:28999\" && $4 == \"[Reverse]\")' " + word(state) + " > " + word(state+".next") + "; mv " + word(state+".next") + " " + word(state) + "; exit 1"
	}
	body := "set -eu\nprintf '%s\\n' \"$*\" >> " + word(log) + "\n" +
		"[ \"$1\" = -t ] && [ \"$2\" = selected ] || exit 30\n" +
		"case \"$3\" in\n shell) case \"$4\" in *\"'bm' 'get' '--udid'\"*) cat " + word(udid) + ";; *\"'/proc/sys/kernel/random/boot_id'\"*) cat " + word(boot) + ";; *) exit 31;; esac;;\n" +
		"fport) case \"$4\" in ls) if [ -f " + word(state) + " ]; then cat " + word(state) + "; else printf '[Empty]\\n'; fi; " +
		"for identity in boot udid; do [ ! -f " + word(root) + "/after-$identity ] || cp " + word(root) + "/after-$identity " + word(root) + "/$identity; done;;\n" +
		"rm) [ \"$5\" = tcp:18899 ] && [ \"$6\" = tcp:28999 ] || exit 32; " + deletion + ";; *) exit 33;; esac;;\n" +
		"rport) [ \"$4\" = tcp:18899 ] && [ \"$5\" = tcp:28999 ] || exit 34; printf 'selected tcp:18899 tcp:28999 [Reverse]\\nneighbor tcp:18899 tcp:28999 [Reverse]\\n' > " + word(state) + ";;\n *) exit 35;; esac\n"
	return New(fakeTool(t, body), nil), state, log, boot
}
func hdcRoute(t *testing.T, p *Provider) proxyroute.Route {
	t.Helper()
	d := contracts.Device{DeviceID: "device", Platform: "harmony", Kind: "unknown", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected"}
	metadata, err := p.PlanProxyRoute(context.Background(), d, "127.0.0.1:28999", 18899)
	if err != nil {
		t.Fatal(err)
	}
	if metadata["boot"] != proxyTestBoot {
		t.Fatal("actual boot not pinned", metadata)
	}
	return proxyroute.Route{RouteID: "route", DeviceID: d.DeviceID, Platform: "harmony", PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget, Kind: "reverse", HostAddress: "127.0.0.1:28999", ProxyAddress: "127.0.0.1:18899", Metadata: metadata}
}
func TestProxyReverseUsesRPortAndExactTargetReadback(t *testing.T) {
	p, _, log, _ := proxyHDC(t, "")
	route := hdcRoute(t, p)
	if proof, err := p.OpenProxyRoute(context.Background(), route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	if err := p.VerifyProxyRoute(context.Background(), route); err != nil {
		t.Fatal(err)
	}
	if proof, err := p.CloseProxyRoute(context.Background(), route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	commands, _ := os.ReadFile(log)
	if strings.Count(string(commands), "rport tcp:18899 tcp:28999") != 1 || strings.Count(string(commands), "fport rm tcp:18899 tcp:28999") != 1 || strings.Contains(string(commands), "-t neighbor") || strings.Contains(string(commands), "fport tcp:") {
		t.Fatal(string(commands))
	}
	if err := p.VerifyProxyRoute(context.Background(), route); err == nil {
		t.Fatal("absent reverse still ready")
	}
}
func TestProxyReverseRefusesAmbiguousForwardAndUnknownBoot(t *testing.T) {
	for _, which := range []string{"same tuple forward", "changed remote", "boot changed", "deletion unresolved"} {
		t.Run(which, func(t *testing.T) {
			p, state, log, boot := proxyHDC(t, "exit 0")
			route := hdcRoute(t, p)
			if _, err := p.OpenProxyRoute(context.Background(), route); err != nil {
				t.Fatal(err)
			}
			switch which {
			case "same tuple forward":
				raw, _ := os.ReadFile(state)
				if err := os.WriteFile(state, append(raw, []byte("selected tcp:18899 tcp:28999 [Forward]\n")...), 0600); err != nil {
					t.Fatal(err)
				}
			case "changed remote":
				if err := os.WriteFile(state, []byte("selected tcp:18899 tcp:29999 [Reverse]\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "boot changed":
				if err := os.WriteFile(boot, []byte("permission denied"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if proof, err := p.CloseProxyRoute(context.Background(), route); err == nil || proof != "" {
				t.Fatal("uncertain route settled", proof, err)
			}
			commands, _ := os.ReadFile(log)
			want := 0
			if which == "deletion unresolved" {
				want = 1
			}
			if strings.Count(string(commands), "fport rm") != want {
				t.Fatal("unsafe deletion", string(commands))
			}
		})
	}
}
func TestProxyDirectCaptureDoesNotRequireBootOrNativePreparation(t *testing.T) {
	p := New(filepath.Join(t.TempDir(), "not-invoked"), nil)
	metadata, err := p.PlanProxyRoute(context.Background(), contracts.Device{}, "192.0.2.1:28999", 0)
	if err != nil || metadata["direction"] != "direct" {
		t.Fatal(metadata, err)
	}
}

func TestProxyAbsenceInspectionIsReadOnlyAndPinsBothIdentityReads(t *testing.T) {
	for _, which := range []string{"absent", "neighbor only", "forward only", "present", "replaced", "duplicate", "malformed", "bounded inventory", "empty unconfirmed", "boot changed", "hardware changed", "target changed", "boot changes during inventory", "hardware changes during inventory"} {
		t.Run(which, func(t *testing.T) {
			p, state, log, boot := proxyHDC(t, "")
			route := hdcRoute(t, p)
			root := filepath.Dir(boot)
			inventory := "[Empty]\n"
			switch which {
			case "neighbor only":
				inventory = "neighbor tcp:18899 tcp:28999 [Reverse]\n"
			case "forward only":
				inventory = "selected tcp:18899 tcp:28999 [Forward]\n"
			case "present":
				inventory = "selected tcp:18899 tcp:28999 [Reverse]\n"
			case "replaced":
				inventory = "selected tcp:18899 tcp:29999 [Reverse]\n"
			case "duplicate":
				inventory = "selected tcp:18899 tcp:28999 [Reverse]\nselected tcp:18899 tcp:28999 [Reverse]\n"
			case "malformed":
				inventory = "selected tcp:18899 tcp:28999\n"
			case "bounded inventory":
				ending := " tcp:18899 tcp:28999 [Reverse]\n"
				inventory = strings.Repeat("x", (4<<20)-len(ending)) + ending + "selected tcp:18899 tcp:28999 [Reverse]\n"
			case "empty unconfirmed":
				inventory = ""
			case "boot changed":
				if err := os.WriteFile(boot, []byte("00000000-0000-4000-8000-000000000001"), 0600); err != nil {
					t.Fatal(err)
				}
			case "hardware changed":
				if err := os.WriteFile(filepath.Join(root, "udid"), []byte("neighbor"), 0600); err != nil {
					t.Fatal(err)
				}
			case "target changed":
				route.DebugTarget = "neighbor"
			case "boot changes during inventory":
				if err := os.WriteFile(filepath.Join(root, "after-boot"), []byte("00000000-0000-4000-8000-000000000001"), 0600); err != nil {
					t.Fatal(err)
				}
			case "hardware changes during inventory":
				if err := os.WriteFile(filepath.Join(root, "after-udid"), []byte("neighbor"), 0600); err != nil {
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
			wantClosed := which == "absent" || which == "neighbor only" || which == "forward only"
			if wantClosed && (err != nil || proof == "") || !wantClosed && (err == nil || proof != "") {
				t.Fatal("incorrect absence claim", proof, err)
			}
			commands, readErr := os.ReadFile(log)
			remaining, stateErr := os.ReadFile(state)
			if readErr != nil || stateErr != nil || string(remaining) != inventory || strings.Contains(string(commands), "fport rm") || strings.Contains(string(commands), "rport") || strings.Contains(string(commands), "-t neighbor") {
				t.Fatal("inspection mutated or changed target", string(commands), string(remaining), readErr, stateErr)
			}
			if wantClosed {
				before, after, found := strings.Cut(string(commands), "-t selected fport ls\n")
				if !found || !strings.Contains(before, "--udid") || !strings.Contains(before, "/proc/sys/kernel/random/boot_id") || !strings.Contains(after, "--udid") || !strings.Contains(after, "/proc/sys/kernel/random/boot_id") {
					t.Fatal("absence was not bracketed by hardware and boot", string(commands))
				}
			}
		})
	}
}

func TestProxyCurrentOwnerRemovalPreservesNeighbor(t *testing.T) {
	p, state, _, _ := proxyHDC(t, "")
	route := hdcRoute(t, p)
	neighbor := "neighbor tcp:18899 tcp:28999 [Reverse]\nselected tcp:19999 tcp:29999 [Reverse]\n"
	if err := os.WriteFile(state, []byte("selected tcp:18899 tcp:28999 [Reverse]\n"+neighbor), 0600); err != nil {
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

func simulatorProxyRoute(t *testing.T) (*recoveryHostFixture, string, proxyroute.Route) {
	t.Helper()
	p, _, log, boot := proxyHDC(t, "")
	f := newRecoveryHost(t)
	f.hardware = testUDID
	f.d.PlatformIdentityRef = "harmony:" + testUDID
	f.p.Tool = p.Tool
	r := f.reader()
	f.p.runtimeReader = &r
	body, err := os.ReadFile(p.Tool)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Tool, []byte(strings.ReplaceAll(string(body), "selected", f.d.DebugTarget)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boot, []byte("permission denied"), 0600); err != nil {
		t.Fatal(err)
	}
	metadata, err := f.p.PlanProxyRoute(context.Background(), f.d, "127.0.0.1:28999", 18899)
	if err != nil || metadata["runtime"] == "" || metadata["boot"] != "" {
		t.Fatal("simulator route did not pin its official VM", metadata, err)
	}
	return f, log, proxyroute.Route{RouteID: "simulator-route", DeviceID: f.d.DeviceID, Platform: f.d.Platform,
		RuntimeKind: f.d.Kind, PlatformIdentityRef: f.d.PlatformIdentityRef, DebugTarget: f.d.DebugTarget,
		Kind: "reverse", HostAddress: "127.0.0.1:28999", ProxyAddress: "127.0.0.1:18899", Metadata: metadata}
}

func TestSimulatorProxyRouteUsesOfficialRuntimeWithoutGuestBootOrNativeControl(t *testing.T) {
	f, log, route := simulatorProxyRoute(t)
	ctx := context.Background()
	if proof, err := f.p.OpenProxyRoute(ctx, route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	if err := f.p.VerifyProxyRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if proof, err := f.p.CloseProxyRoute(ctx, route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	if proof, err := f.p.ConfirmProxyRouteAbsent(ctx, route); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	commands, err := os.ReadFile(log)
	if err != nil || strings.Contains(string(commands), "boot_id") || strings.Count(string(commands), "rport tcp:18899 tcp:28999") != 1 || strings.Count(string(commands), "fport rm tcp:18899 tcp:28999") != 1 {
		t.Fatal("unexpected carrier mutation or guest boot dependency", string(commands), err)
	}
}

func TestSimulatorProxyRouteRejectsReplacedOrUnconfirmedRuntime(t *testing.T) {
	for _, which := range []string{"process birth", "host boot", "hardware", "inventory missing", "invalid recorded runtime", "physical kind"} {
		t.Run(which, func(t *testing.T) {
			f, log, route := simulatorProxyRoute(t)
			if _, err := f.p.OpenProxyRoute(context.Background(), route); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(log, nil, 0600); err != nil {
				t.Fatal(err)
			}
			switch which {
			case "process birth":
				f.process.Seconds++
				f.processes[f.process.PID] = f.process
			case "host boot":
				f.host = "00000000-0000-4000-8000-000000000001"
			case "hardware":
				f.hardware = strings.Repeat("B", 64)
			case "inventory missing":
				f.failTool = f.p.socketTool
			case "invalid recorded runtime":
				route.Metadata["runtime"] = "{}"
			case "physical kind":
				route.RuntimeKind = "physical"
			}
			if proof, err := f.p.CloseProxyRoute(context.Background(), route); err == nil || proof != "" {
				t.Fatal("unconfirmed carrier was changed or claimed closed", proof, err)
			}
			if proof, err := f.p.ConfirmProxyRouteAbsent(context.Background(), route); err == nil || proof != "" {
				t.Fatal("unconfirmed carrier established absence", proof, err)
			}
			commands, err := os.ReadFile(log)
			if err != nil || strings.Contains(string(commands), "fport rm") || strings.Contains(string(commands), "rport") {
				t.Fatal("changed runtime dispatched a mutation", string(commands), err)
			}
		})
	}
}
