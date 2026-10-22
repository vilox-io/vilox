package harmony

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUiTestBridgeProductRequiresOneMatchingNativeLibrary(t *testing.T) {
	for _, test := range []struct {
		name, architecture string
		machines           []uint16
		ok                 bool
	}{
		{"arm64", "arm64", []uint16{183}, true}, {"x86_64", "x86_64", []uint16{62}, true},
		{"wrong machine", "arm64", []uint16{62}, false}, {"missing", "arm64", nil, false},
		{"duplicate", "arm64", []uint16{183, 183}, false}, {"unknown architecture", "arm", []uint16{183}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.hap")
			f, e := os.Create(path)
			if e != nil {
				t.Fatal(e)
			}
			z := zip.NewWriter(f)
			for _, machine := range test.machines {
				w, e := z.Create("resources/rawfile/vilox-uitest-bridge-" + test.architecture + ".so")
				if e != nil {
					t.Fatal(e)
				}
				if _, e = w.Write(bridgeELFFixture(machine)); e != nil {
					t.Fatal(e)
				}
			}
			if e = z.Close(); e != nil {
				t.Fatal(e)
			}
			if e = f.Close(); e != nil {
				t.Fatal(e)
			}
			raw, e := uiTestBridgeArtifact(path, test.architecture)
			if (e == nil) != test.ok || test.ok && len(raw) != 64 {
				t.Fatalf("native product admission: %d %v", len(raw), e)
			}
		})
	}
}

func TestUiTestProcessArgumentsRejectTextTruncation(t *testing.T) {
	for _, raw := range []string{"uitest", "75 69 74 65 73 74", "75 69 xx 00", "75  0000"} {
		if _, err := uiTestProcessArguments([]byte(raw)); err == nil {
			t.Fatalf("accepted incomplete command %q", raw)
		}
	}
	args, err := uiTestProcessArguments([]byte("75 69 74 65 73 74 00 73 74 61 72 74 2d 64 61 65 6d 6f 6e 00"))
	if err != nil || len(args) != 2 || args[0] != "uitest" || args[1] != "start-daemon" {
		t.Fatal(args, err)
	}
}

const bridgePID = 4213
const bridgeSource = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const bridgeProduct = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const bridgeBinding = "cccccccccccccccccccccccccccccccc"

func bridgePreparation() (contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device) {
	r, resource, carrier := carrierPreparation()
	r.BindingProof["harmonyBootIdentity"] = carrierBoot
	r.BindingProof["harmonyUiTestSourceHash"] = bridgeSource
	r.BindingProof["harmonyUiTestArtifactHash"] = bridgeProduct
	r.BindingProof["controllerBinding"] = bridgeBinding
	r.CandidateDevice.ControllerBinding, carrier.ControllerBinding = bridgeBinding, bridgeBinding
	resource.Kind = "harmony_uitest_process"
	resource.ResourceID = r.PreparationID + ":" + resource.Kind
	return r, resource, carrier
}

func bridgeArguments(r contracts.PreparationRecord) string {
	name, _ := uiTestBridgeName(r)
	value := hex.EncodeToString([]byte("/system/bin/uitest\x00start-daemon\x00singleness\x00--extension-name\x00" + name + "\x00" + bridgeBinding + "\x0037192\x00"))
	var words []string
	for len(value) > 0 {
		words, value = append(words, value[:2]), value[2:]
	}
	return strings.Join(words, " ")
}

func bridgeServer(t *testing.T, r *contracts.PreparationRecord, handler http.HandlerFunc) {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	_, port, err := net.SplitHostPort(s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r.BindingProof["harmonyUiTestForwardPort"], _ = strconv.Atoi(port)
}

func TestUiTestBridgeControlPinsRecordedSourceAndProcess(t *testing.T) {
	for _, which := range []string{"recorded source", "other source", "other binding", "other process", "redirect", "oversized", "missing recorded source"} {
		t.Run(which, func(t *testing.T) {
			r, _, _ := bridgePreparation()
			identity := uiTestBridgeIdentity{SourceHash: bridgeSource, ControllerBinding: bridgeBinding, PID: bridgePID}
			bridgeServer(t, &r, func(w http.ResponseWriter, request *http.Request) {
				value := identity
				if request.Method != http.MethodGet || request.URL.Path != "/"+bridgeBinding+"/hello" {
					t.Error("incorrect control operation", request.Method, request.URL.Path)
				}
				switch which {
				case "other source":
					value.SourceHash = bridgeProduct
				case "other binding":
					value.ControllerBinding = strings.Repeat("d", 32)
				case "other process":
					value.PID++
				case "redirect":
					http.Redirect(w, request, "/other", http.StatusTemporaryRedirect)
					return
				case "oversized":
					fmt.Fprint(w, strings.Repeat(" ", 4097))
					return
				}
				json.NewEncoder(w).Encode(value)
			})
			if which == "missing recorded source" {
				delete(r.BindingProof, "harmonyUiTestSourceHash")
			}
			value, err := uiTestBridgeRequest(context.Background(), r, "hello", bridgePID)
			if which == "recorded source" {
				if err != nil || value != identity {
					t.Fatal(value, err)
				}
			} else if err == nil {
				t.Fatal("unconfirmed identity was accepted", value)
			}
		})
	}
}

type bridgeLifecycleTool struct {
	tool, log, closed string
}

func bridgeTool(t *testing.T, r contracts.PreparationRecord, target, inventory, overrides string) bridgeLifecycleTool {
	t.Helper()
	root := t.TempDir()
	log, closed := filepath.Join(root, "commands"), filepath.Join(root, "closed")
	body := "set -eu\nprintf '%s\\n' \"$*\" >> " + word(log) + "\n" +
		"[ \"$2\" = " + word(target) + " ] || exit 12\n" +
		"case \"$4\" in\n" + overrides +
		" *\"'bm' 'get' '--udid'\"*) printf '" + testUDID + "\\n';;\n" +
		" *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) printf '" + carrierBoot + "\\n';;\n" +
		" *\"'ps' '-A' '-o' 'PID,NAME'\"*) if [ -f " + word(closed) + " ]; then printf 'PID NAME\\n100 hdcd\\n'; else printf '%b' " + word(inventory) + "; fi;;\n" +
		" *\"'od' '-An' '-tx1' '-v' '/proc/4213/cmdline'\"*) printf '%s\\n' " + word(bridgeArguments(r)) + ";;\n" +
		" *\"'cat' '/proc/4213/stat'\"*) printf '4213 (uitest) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\\n';;\n" +
		" *\"'sh' '-c' 'set -eu;\"*) touch " + word(closed) + "; printf signal-sent;;\n" +
		" *\"'rm' '-f' '/data/local/tmp/vilox-uitest-prepare_test.so'\"*) :;;\n" +
		" *\"'sh' '-c' 'if [ -e\"*) printf absent;;\n" +
		" *) exit 13;;\nesac\n"
	return bridgeLifecycleTool{tool: fakeTool(t, body), log: log, closed: closed}
}

func (tool bridgeLifecycleTool) commands(t *testing.T) string {
	t.Helper()
	value, err := os.ReadFile(tool.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(value)
}

func TestUiTestBridgeFindsCompleteOwnedCommandAndBirth(t *testing.T) {
	for _, which := range []string{"owned", "truncated text", "truncated inventory", "duplicate pid", "changed arguments", "changed birth", "multiple owners"} {
		t.Run(which, func(t *testing.T) {
			r, _, _ := bridgePreparation()
			inventory, overrides := "PID NAME\n4213 uitest\n", ""
			switch which {
			case "truncated text":
				overrides = " *\"'od'\"*) printf uitest;;\n"
			case "truncated inventory":
				inventory = strings.TrimSuffix(inventory, "\n")
			case "duplicate pid":
				inventory += "4213 uitest\n"
			case "changed arguments":
				overrides = " *\"'od'\"*) printf '%s\\n' " + word(strings.ReplaceAll(bridgeArguments(r), "63 63", "64 64")) + ";;\n"
			case "changed birth":
				overrides = " *\"'/proc/4213/stat'\"*) printf '4213 (uitest) truncated\\n';;\n"
			case "multiple owners":
				inventory += "4214 uitest\n"
				overrides = " *\"'/proc/4214/cmdline'\"*) printf '%s\\n' " + word(bridgeArguments(r)) + ";;\n"
			}
			tool := bridgeTool(t, r, r.BaseDevice.DebugTarget, inventory, overrides)
			process, err := New(tool.tool, nil).uiTestBridgeProcess(context.Background(), r, r.BaseDevice)
			if which == "owned" {
				if err != nil || process.PID != bridgePID || process.Start != "9999" || process.Arguments == "" {
					t.Fatal(process, err)
				}
			} else if err == nil {
				t.Fatal("unconfirmed owned process was accepted", process)
			}
		})
	}
}

func TestUiTestBridgeStartPersistsOnlyCrossCheckedProcessIdentity(t *testing.T) {
	for _, which := range []string{"started", "wrong hello pid", "missing source binding"} {
		t.Run(which, func(t *testing.T) {
			r, resource, _ := bridgePreparation()
			r.Steps = []contracts.PreparationStep{{Kind: "uitest_start", ResourceIDs: []string{resource.ResourceID}}}
			r.Resources = []contracts.ResourceClosure{resource}
			if which == "missing source binding" {
				delete(r.BindingProof, "harmonyUiTestSourceHash")
			}
			tool := bridgeTool(t, r, r.BaseDevice.DebugTarget, "PID NAME\n4213 uitest\n", " *\"'uitest' 'start-daemon'\"*) printf started;;\n")
			bridgeServer(t, &r, func(w http.ResponseWriter, request *http.Request) {
				pid := bridgePID
				if which == "wrong hello pid" {
					pid++
				}
				json.NewEncoder(w).Encode(uiTestBridgeIdentity{SourceHash: bridgeSource, ControllerBinding: bridgeBinding, PID: pid})
			})
			result, err := New(tool.tool, nil).startUiTestBridge(context.Background(), r, 0)
			if which == "started" {
				if err != nil || result.Binding["harmonyUiTestPID"] != bridgePID || result.Binding["harmonyUiTestProcessStart"] != "9999" || len(result.Resources) != 1 || result.Resources[0].ProofRef == "" {
					t.Fatal(result, err)
				}
			} else if err == nil || len(result.Binding) != 0 || len(result.Resources) != 0 {
				t.Fatal("unconfirmed process was published", result, err)
			}
			starts := strings.Count(tool.commands(t), "'uitest' 'start-daemon'")
			if which == "missing source binding" && starts != 0 || which != "missing source binding" && starts != 1 {
				t.Fatal("launch was replayed or emitted without identity", starts)
			}
		})
	}
}

func TestUiTestBridgeCloseRequiresActualProcessAbsence(t *testing.T) {
	for _, which := range []string{"close", "launch response lost", "ack only", "other pid", "reused pid"} {
		t.Run(which, func(t *testing.T) {
			r, resource, _ := bridgePreparation()
			if which != "launch response lost" {
				r.BindingProof["harmonyUiTestPID"], r.BindingProof["harmonyUiTestProcessStart"] = bridgePID, "9999"
			}
			if which == "reused pid" {
				r.BindingProof["harmonyUiTestProcessStart"] = "9998"
			}
			tool := bridgeTool(t, r, r.BaseDevice.DebugTarget, "PID NAME\n4213 uitest\n", "")
			var closes atomic.Int32
			bridgeServer(t, &r, func(w http.ResponseWriter, request *http.Request) {
				pid := bridgePID
				if which == "other pid" {
					pid++
				}
				if request.Method == http.MethodPost {
					closes.Add(1)
					if which != "ack only" {
						if err := os.WriteFile(tool.closed, nil, 0600); err != nil {
							t.Error(err)
						}
					}
				}
				json.NewEncoder(w).Encode(uiTestBridgeIdentity{SourceHash: bridgeSource, ControllerBinding: bridgeBinding, PID: pid})
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			proof, err := New(tool.tool, nil).ClosePreparationResource(ctx, r, resource)
			if which == "close" || which == "launch response lost" {
				if err != nil || proof == "" || closes.Load() != 1 {
					t.Fatal(proof, err, closes.Load())
				}
			} else if err == nil || proof != "" {
				t.Fatal("ACK or changed process became closure", proof, err)
			}
			if which == "ack only" && closes.Load() != 1 {
				t.Fatal("test did not reach the platform ACK")
			}
			if (which == "other pid" || which == "reused pid") && closes.Load() != 0 {
				t.Fatal("unconfirmed process received close")
			}
			if strings.Contains(tool.commands(t), "kill -TERM") {
				t.Fatal("original carrier bypassed its bound control endpoint")
			}
		})
	}
}

func TestUiTestBridgeExplicitCarrierClosesOnlyExactOwnedProcess(t *testing.T) {
	for _, lostResponse := range []bool{false, true} {
		t.Run(fmt.Sprintf("launch response lost=%t", lostResponse), func(t *testing.T) {
			r, resource, carrier := bridgePreparation()
			if !lostResponse {
				r.BindingProof["harmonyUiTestPID"], r.BindingProof["harmonyUiTestProcessStart"] = bridgePID, "9999"
			}
			before, _ := json.Marshal(r)
			tool := bridgeTool(t, r, carrier.DebugTarget, "PID NAME\n4213 uitest\n", "")
			proof, err := New(tool.tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier)
			if err != nil || proof != "owned-uitest-bridge-closed:harmony_uitest_process:prepare_test" {
				t.Fatal(proof, err)
			}
			after, _ := json.Marshal(r)
			if string(before) != string(after) || r.BaseDevice.DebugTarget != "usb-key" || resource.Status != "pending" {
				t.Fatal("replacement carrier changed original ownership")
			}
			commands := tool.commands(t)
			for _, guard := range []string{"/proc/sys/kernel/random/boot_id", carrierBoot, "/proc/4213/stat", "9999", "/proc/4213/cmdline", strings.ReplaceAll(bridgeArguments(r), " ", ""), bridgeProduct, "/data/local/tmp/vilox-uitest-prepare_test.so", "kill -TERM 4213"} {
				if !strings.Contains(commands, guard) {
					t.Fatalf("signal lacked identity guard %q\n%s", guard, commands)
				}
			}
			if strings.Count(commands, "kill -TERM") != 1 || strings.Contains(commands, "fport") || strings.Contains(commands, "usb-key") {
				t.Fatal("replacement carrier rewrote forward, used old carrier, or repeated stop", commands)
			}
		})
	}
}

func TestUiTestBridgeCarrierRetainsUnknownClosureAndOwnershipChanges(t *testing.T) {
	for _, which := range []string{"wrong hardware", "wrong boot", "missing source", "missing product", "changed pid", "changed birth", "partial birth", "invalid pid", "signal rejected", "signal ack only", "late boot change", "forward"} {
		t.Run(which, func(t *testing.T) {
			r, resource, carrier := bridgePreparation()
			r.BindingProof["harmonyUiTestPID"], r.BindingProof["harmonyUiTestProcessStart"] = bridgePID, "9999"
			overrides := ""
			switch which {
			case "wrong hardware":
				overrides = " *\"'bm'\"*) printf '" + strings.Repeat("D", 64) + "\\n';;\n"
			case "wrong boot":
				overrides = " *\"'/proc/sys/kernel/random/boot_id'\"*) printf '" + laterBoot + "\\n';;\n"
			case "missing source":
				delete(r.BindingProof, "harmonyUiTestSourceHash")
			case "missing product":
				delete(r.BindingProof, "harmonyUiTestArtifactHash")
			case "changed pid":
				r.BindingProof["harmonyUiTestPID"] = bridgePID + 1
			case "changed birth":
				r.BindingProof["harmonyUiTestProcessStart"] = "9998"
			case "partial birth":
				delete(r.BindingProof, "harmonyUiTestPID")
			case "invalid pid":
				r.BindingProof["harmonyUiTestPID"] = "not-a-pid"
				delete(r.BindingProof, "harmonyUiTestProcessStart")
			case "signal rejected":
				overrides = " *\"'sh' '-c' 'set -eu;\"*) exit 35;;\n"
			case "signal ack only":
				overrides = " *\"'sh' '-c' 'set -eu;\"*) printf signal-sent;;\n"
			case "forward":
				resource.Kind = "harmony_uitest_forward"
			}
			tool := bridgeTool(t, r, carrier.DebugTarget, "PID NAME\n4213 uitest\n", overrides)
			if which == "late boot change" {
				// The inventory disappears after the supported stop, but a reboot
				// before the final identity read cannot be hidden by its ACK.
				raw, err := os.ReadFile(tool.tool)
				if err != nil {
					t.Fatal(err)
				}
				old := "printf '" + carrierBoot + "\\n';;"
				new := "if [ -f " + word(tool.closed) + " ]; then printf '" + laterBoot + "\\n'; else printf '" + carrierBoot + "\\n'; fi;;"
				if err := os.WriteFile(tool.tool, []byte(strings.ReplaceAll(string(raw), old, new)), 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if proof, err := New(tool.tool, nil).ClosePreparationResourceVia(ctx, r, resource, carrier); err == nil || proof != "" {
				t.Fatal("unconfirmed closure retired source", proof, err)
			}
			commands := tool.commands(t)
			maySignal := which == "signal rejected" || which == "signal ack only" || which == "late boot change"
			if !maySignal && strings.Contains(commands, "kill -TERM") {
				t.Fatal("unconfirmed owner received signal", commands)
			}
			if maySignal && strings.Count(commands, "kill -TERM") != 1 {
				t.Fatal("test did not reach the supported signal", commands)
			}
		})
	}
}

func TestUiTestBridgeRebootOnlyProvesReadOnlyAbsence(t *testing.T) {
	for _, which := range []string{"gone", "present", "boot changes during read"} {
		t.Run(which, func(t *testing.T) {
			r, resource, _ := bridgePreparation()
			inventory := "PID NAME\n100 hdcd\n"
			if which == "present" {
				inventory += "4213 uitest\n"
			}
			overrides := " *\"'/proc/sys/kernel/random/boot_id'\"*) printf '" + laterBoot + "\\n';;\n"
			if which == "boot changes during read" {
				marker := filepath.Join(t.TempDir(), "read")
				overrides = " *\"'/proc/sys/kernel/random/boot_id'\"*) if [ -f " + word(marker) + " ]; then printf '" + carrierBoot + "\\n'; else touch " + word(marker) + "; printf '" + laterBoot + "\\n'; fi;;\n"
			}
			tool := bridgeTool(t, r, r.BaseDevice.DebugTarget, inventory, overrides)
			proof, err := New(tool.tool, nil).ClosePreparationResource(context.Background(), r, resource)
			if which == "gone" {
				if err != nil || proof == "" {
					t.Fatal(proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("unconfirmed reboot retired source", proof, err)
			}
			commands := tool.commands(t)
			if strings.Contains(commands, "kill -TERM") || strings.Contains(commands, "'rm'") {
				t.Fatal("new boot granted old process ownership", commands)
			}
		})
	}
}

func TestUiTestBridgeMaterialCannotDisappearBeforeItsSource(t *testing.T) {
	for _, which := range []string{"closed", "process present", "delete ack only"} {
		t.Run(which, func(t *testing.T) {
			r, resource, carrier := bridgePreparation()
			resource.Kind = "harmony_uitest_material"
			inventory, overrides := "PID NAME\n100 hdcd\n", ""
			if which == "process present" {
				inventory += "4213 uitest\n"
			}
			if which == "delete ack only" {
				overrides = " *\"'sh' '-c' 'if [ -e\"*) printf present;;\n"
			}
			tool := bridgeTool(t, r, carrier.DebugTarget, inventory, overrides)
			proof, err := New(tool.tool, nil).ClosePreparationResourceVia(context.Background(), r, resource, carrier)
			if which == "closed" {
				if err != nil || proof == "" {
					t.Fatal(proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("live source or ACK became material closure", proof, err)
			}
			commands := tool.commands(t)
			if which == "process present" && strings.Contains(commands, "'rm'") {
				t.Fatal("live source lost frozen executable")
			}
			if strings.Contains(commands, "kill -TERM") || strings.Contains(commands, "fport") || strings.Contains(commands, "usb-key") {
				t.Fatal("material cleanup changed another resource", commands)
			}
		})
	}
}
