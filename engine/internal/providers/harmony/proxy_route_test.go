package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const proxyTestBoot = "694229a4-f7cb-4da6-a088-ec698982d232"

func TestProxyPreflightDistinguishesUnconfirmedIdentityFromChanged(t *testing.T) {
	for _, tc := range []struct{ name, udid, code string }{
		{"unreadable identity", "", "HARMONY_DEBUG_CARRIER_IDENTITY_UNCONFIRMED"},
		{"different identity", strings.Repeat("A", 64), "HARMONY_DEBUG_CARRIER_IDENTITY_CHANGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, log, boot := proxyHDC(t, "")
			route := hdcRoute(t, p)
			if err := os.WriteFile(filepath.Join(filepath.Dir(boot), "udid"), []byte(tc.udid), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := p.OpenProxyRoute(context.Background(), route)
			var rejected *proxyroute.Error
			if !errors.As(err, &rejected) || !rejected.BeforeEffect || rejected.Code != "HARMONY_PROXY_REVERSE_PRECHECK_FAILED" || !slices.Contains(providers.FailureCodes(err), tc.code) {
				t.Fatal(err, providers.FailureCodes(err))
			}
			if tc.udid == "" && !slices.Contains(providers.FailureCodes(err), "HARMONY_UDID_UNCONFIRMED") {
				t.Fatal("missing identity-read cause", providers.FailureCodes(err))
			}
			commands, err := os.ReadFile(log)
			if err != nil || strings.Contains(string(commands), "rport ") {
				t.Fatal("preflight failure dispatched a route", err, string(commands))
			}
		})
	}
}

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
		"case \"$3\" in\n shell) case \"$4\" in *\"'/proc/net/tcp'\"*) cat " + word(root+"/tcp") + "; if [ -f " + word(root+"/after-port-udid") + " ]; then cp " + word(root+"/after-port-udid") + " " + word(udid) + "; fi;; *\"'bm' 'get' '--udid'\"*) cat " + word(udid) + ";; *\"'/proc/sys/kernel/random/boot_id'\"*) cat " + word(boot) + ";; *) exit 31;; esac;;\n" +
		"fport) case \"$4\" in ls) if [ -f " + word(state) + " ]; then cat " + word(state) + "; else printf '[Empty]\\n'; fi; " +
		"for identity in boot udid; do [ ! -f " + word(root) + "/after-$identity ] || cp " + word(root) + "/after-$identity " + word(root) + "/$identity; done;;\n" +
		"rm) [ \"$5\" = tcp:18899 ] && [ \"$6\" = tcp:28999 ] || exit 32; " + deletion + ";; *) exit 33;; esac;;\n" +
		"rport) [ \"$4\" = tcp:18899 ] && [ \"$5\" = tcp:28999 ] || exit 34; printf 'selected tcp:18899 tcp:28999 [Reverse]\\nneighbor tcp:18899 tcp:28999 [Reverse]\\n' > " + word(state) + ";;\n *) exit 35;; esac\n"
	return New(fakeTool(t, body), nil), state, log, boot
}

func TestProxyPortsReadsPhoneNamespaceWithoutChangingMappings(t *testing.T) {
	for _, changed := range []bool{false, true} {
		p, _, log, boot := proxyHDC(t, "")
		root := filepath.Dir(boot)
		raw := "sl local_address rem_address st\n0: 0100007F:C000 00000000:0000 0A\nsl local_address remote_address st\n1: 408408245CE630B424B6FD59BA60A19B:C004 00000000000000000000000000000000:0000 09\n"
		if err := os.WriteFile(filepath.Join(root, "tcp"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if changed {
			if err := os.WriteFile(filepath.Join(root, "after-port-udid"), []byte(strings.Repeat("b", 64)), 0600); err != nil {
				t.Fatal(err)
			}
		}
		d := contracts.Device{DeviceID: "selected", Platform: "harmony", Kind: "unknown", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected"}
		ports, err := p.ProxyPorts(context.Background(), d)
		if changed && err == nil || !changed && (err != nil || !ports[49152] || !ports[49156] || len(ports) != 2) {
			t.Fatal(ports, err)
		}
		commands, err := os.ReadFile(log)
		if err != nil || strings.Contains(string(commands), "rport ") || strings.Contains(string(commands), "fport ") || !strings.Contains(string(commands), "'/proc/net/tcp' '/proc/net/tcp6'") {
			t.Fatal("port inventory mutated the carrier", string(commands), err)
		}
	}
}
func hdcRoute(t *testing.T, p *Provider) proxyroute.Route {
	t.Helper()
	d := contracts.Device{DeviceID: "device", Platform: "harmony", Kind: "unknown", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected"}
	metadata, err := p.PlanProxyRoute(context.Background(), d, "127.0.0.1:28999", 18899)
	if err != nil {
		t.Fatal(err)
	}
	if metadata["boot"] != "" || metadata["runtime"] != "" {
		t.Fatal("network route depends on executor or phone runtime", metadata)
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
	if proof, err := p.CloseProxyRoute(context.Background(), route, proxyroute.Device(route), func() error { return nil }); err != nil || proof == "" {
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
func TestProxyReverseRefusesAmbiguousForwardOrUnresolvedRemoval(t *testing.T) {
	for _, which := range []string{"same tuple forward", "changed remote", "deletion unresolved"} {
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
			if proof, err := p.CloseProxyRoute(context.Background(), route, proxyroute.Device(route), func() error { return nil }); err == nil || proof != "" {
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
	for _, which := range []string{"absent", "neighbor only", "forward only", "present", "replaced", "duplicate", "malformed", "bounded inventory", "empty unconfirmed", "hardware changed", "target changed", "hardware changes during inventory"} {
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
				if !found || !strings.Contains(before, "--udid") || !strings.Contains(after, "--udid") {
					t.Fatal("absence was not bracketed by current hardware", string(commands))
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
	if proof, err := p.CloseProxyRoute(context.Background(), route, proxyroute.Device(route), func() error { return nil }); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	remaining, err := os.ReadFile(state)
	if err != nil || string(remaining) != neighbor {
		t.Fatal("neighbor mapping changed", string(remaining), err)
	}
}

func TestProxyRouteAcrossPhysicalAndSimulatorNeedsNeitherNativeSessionNorBootNonce(t *testing.T) {
	for _, kind := range []string{"physical", "simulator"} {
		t.Run(kind, func(t *testing.T) {
			p, _, log, boot := proxyHDC(t, "")
			if err := os.WriteFile(boot, []byte("permission denied"), 0600); err != nil {
				t.Fatal(err)
			}
			device := contracts.Device{DeviceID: "device", Platform: "harmony", Kind: kind, PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "selected"}
			metadata, err := p.PlanProxyRoute(context.Background(), device, "127.0.0.1:28999", 18899)
			if err != nil {
				t.Fatal(err)
			}
			route := proxyroute.Route{RouteID: "route", DeviceID: device.DeviceID, Platform: "harmony", RuntimeKind: kind, PlatformIdentityRef: device.PlatformIdentityRef, DebugTarget: device.DebugTarget, Kind: "reverse", HostAddress: "127.0.0.1:28999", ProxyAddress: "127.0.0.1:18899", Metadata: metadata}
			if _, err := p.OpenProxyRoute(context.Background(), route); err != nil {
				t.Fatal(err)
			}
			if _, err := p.CloseProxyRoute(context.Background(), route, proxyroute.Device(route), func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			commands, err := os.ReadFile(log)
			if err != nil || strings.Contains(string(commands), "boot_id") {
				t.Fatal("network route read boot nonce", string(commands), err)
			}
		})
	}
}
