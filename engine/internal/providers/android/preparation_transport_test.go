package android

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type preparationFixture struct {
	provider            *Provider
	record              contracts.PreparationRecord
	artifact, root, log string
}

func newPreparationFixture(t *testing.T) preparationFixture {
	t.Helper()
	artifact := lifecycleAPK(t, "dev.vilox.mobile")
	signer := filepath.Join(os.Getenv("ANDROID_HOME"), "build-tools", "35.0.0", "apksigner")
	if err := os.WriteFile(signer, []byte("#!/bin/sh\nprintf 'Signer #1 certificate SHA-256 digest: "+strings.Repeat("c", 64)+"\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	hash, err := providers.ArtifactHash(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "hash"), []byte(hash), 0600); err != nil {
		t.Fatal(err)
	}
	body := `root=ROOT
printf '%s\n' "$*" >> "$root/commands"
if [ "$1" = forward ] && [ "$2" = --list ]; then
 if [ -f "$root/forward" ]; then cat "$root/forward"; fi; exit
fi
if [ "$1" = devices ]; then
 id=42; if [ -f "$root/reassigned" ]; then id=99; fi
 printf 'List of devices attached\n192.0.2.22:5555 device transport_id:%s\n' "$id"; exit
fi
[ "$1" = -t ] && [ "$2" = 42 ] || exit 11
[ ! -f "$root/retired" ] || exit 12
if [ "$3" = get-state ]; then printf 'device\n'; exit; fi
if [ "$3" = forward ]; then
 case "$4" in
  --no-rebind) printf 'forward\n' >> "$root/effects"; printf '192.0.2.22:5555 %s %s\n' "$5" "$6" > "$root/forward";;
  --list) if [ -f "$root/forward" ]; then cat "$root/forward"; fi;;
  --remove) printf 'remove %s\n' "$5" >> "$root/effects"; rm "$root/forward";;
  *) exit 13;;
 esac
 exit
fi
[ "$3" = shell ] || exit 14
case "$4" in
 *"app-command-ready"*) cat > "$root/app-command"; printf 'app_command\n' >> "$root/effects"; printf 'app-command-ready\n';;
 *"'rm' '-f' '/data/local/tmp/vilox-app-command-"*) printf 'app_command_removed\n' >> "$root/effects";;
 *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
 *"'getprop' 'ro.serialno'"*)
  if [ -f "$root/changed" ]; then printf 'OTHER_DEVICE\n'; else printf 'ANDROID123456\n'; fi;;
 *"'/proc/sys/kernel/random/boot_id'"*)
  if [ -f "$root/rebooted" ]; then printf '654b2e40-d280-4cca-834e-bb9e10fef003\n'; else printf '694229a4-f7cb-4da6-a088-ec698982d232\n'; fi;;
 *"'get-current-user'"*)
  printf '0\n'
  if [ -f "$root/retire-after-check" ]; then touch "$root/retired"; rm "$root/retire-after-check"; fi;;
 *"'pm' 'install-create'"*) printf 'create\n' >> "$root/effects"; printf 'Success: created install session [73]\n';;
 pm)
  case "$5" in
   install-write) printf 'write\n' >> "$root/effects"; cat > "$root/uploaded"; printf 'Success\n';;
   install-commit) printf 'commit\n' >> "$root/effects"; touch "$root/installed"; printf 'Success\n';;
   *) exit 15;;
  esac;;
 content)
  case "$5" in
   write) printf 'bootstrap\n' >> "$root/effects"; cat > "$root/bootstrap";;
   query) python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("Row: 0 "+", ".join(k+"="+(json.dumps(d[k],separators=(",",":")) if isinstance(d[k],list) else str(d[k])) for k in ["deviceId","preparationId","allowedApps","listenHost","port","commandScript"]))' "$root/bootstrap";;
   *) exit 16;;
  esac;;
 *"exec am instrument"*) printf 'launch\n' >> "$root/effects"; touch "$root/launched"; exec sleep 30;;
 *"'content' 'query'"*)
  case "$4" in
   *"/configuration"*) python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("Row: 0 "+", ".join(k+"="+(json.dumps(d[k],separators=(",",":")) if isinstance(d[k],list) else str(d[k])) for k in ["deviceId","preparationId","allowedApps","listenHost","port","commandScript"]))' "$root/bootstrap";;
   *) printf 'preparationId=prepare_owned diagnostic\n';;
  esac;;
 *"'pm' 'path'"*)
  if [ -f "$root/path-error" ]; then printf 'package manager unavailable\n' >&2; exit 1; fi
  if [ -f "$root/path-output" ]; then cat "$root/path-output"; exit; fi
  [ -f "$root/installed" ] || exit 1
  printf 'package:/data/app/~~frozen/dev.vilox.mobile-123/base.apk\n';;
 *"'sha256sum'"*) printf '%s  /data/app/~~frozen/dev.vilox.mobile-123/base.apk\n' "$(cat "$root/hash")";;
 *"'pm' 'list' 'packages' '-U'"*) printf 'package:dev.vilox.mobile uid:10123\n';;
 *"'force-stop'"*) printf 'stop\n' >> "$root/effects"; touch "$root/stopped";;
 *"'ps' '-A' '-o' 'UID,PID,NAME'"*)
  printf 'UID PID NAME\n0 1 init\n2000 100 adbd\n'
  if [ -f "$root/launched" ] && [ ! -f "$root/stopped" ]; then printf '10123 77 dev.vilox.mobile\n'; fi;;
 *"'ps' '-A'"*) printf 'PID NAME\n100 adbd\n';;
 *"'dumpsys' 'package' 'installs'"*)
  if [ -f "$root/abandoned" ] && [ -f "$root/abandoned-history" ]; then cat "$root/abandoned-history";
  elif [ -f "$root/session-history" ]; then cat "$root/session-history";
  else printf 'Historical install sessions:\n'; fi;;
 *"'pm' 'install-abandon'"*) printf 'abandon\n' >> "$root/effects"; touch "$root/abandoned"; printf 'Success\n';;
 *) exit 17;;
esac
`
	body = strings.NewReplacer("ROOT", shellWord(root), "SOURCE_HASH", contracts.NativeSourceHashes["android"]).Replace(body)
	registry := providers.NewRegistry()
	registry.Root = filepath.Join(root, "state")
	registry.Workspace = func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{Apps: map[string]string{"android": "dev.vilox.demo"}}, nil
	}
	p := New(androidFakeTool(t, body), registry)
	r, _, _ := processPreparation()
	r.WorkspaceID, r.StudioInstance = "workspace_fixture", registry.InstanceID
	r.BindingProof, r.Parameters, r.Steps, r.Resources = map[string]any{}, map[string]any{}, nil, nil
	r, err = p.PlanPreparation(context.Background(), r, providers.Preparation{Artifact: artifact, WorkspaceID: r.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = registry.Processes.StopAndWait(ctx, providers.ProcessKey(r))
	})
	return preparationFixture{p, r, artifact, root, filepath.Join(root, "commands")}
}

func (f preparationFixture) mark(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), nil, 0600); err != nil {
		t.Fatal(err)
	}
}
func (f preparationFixture) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}
func (f preparationFixture) assertPinned(t *testing.T) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(f.read(t, "commands")), "\n") {
		if line == "devices -l" || line == "forward --list" || strings.HasPrefix(line, "-t 42 ") {
			continue
		}
		// Reconnection may inspect other current carriers. Only the selected
		// hardware receives preparation effects; no reusable serial is used.
		if strings.HasPrefix(line, "-t ") && strings.Contains(line, "shell 'getprop'") {
			continue
		}
		t.Fatal("unbound preparation command", line)
	}
}
func (f *preparationFixture) execute(t *testing.T, index int) providers.PreparationResult {
	t.Helper()
	result, err := f.provider.ExecutePreparation(context.Background(), f.record, index)
	if err != nil {
		t.Fatal(f.record.Steps[index].Kind, err, f.read(t, "commands"))
	}
	for k, v := range result.Binding {
		f.record.BindingProof[k] = v
	}
	f.record.Steps[index].State = "completed"
	if result.Device.SessionID != "" {
		f.record.CandidateDevice = result.Device
		t.Cleanup(func() { _ = f.provider.Registry.CloseBinding(context.Background(), result.Device) })
	}
	return result
}
func nativePreparationEndpoint(t *testing.T, r contracts.PreparationRecord, observationOK bool) *httptest.Server {
	t.Helper()
	d := r.BaseDevice
	if r.Kind != "wireless" {
		d.SessionID = "native_fixture"
	}
	var screenshot bytes.Buffer
	if err := png.Encode(&screenshot, image.NewRGBA(image.Rect(0, 0, 1, 2))); err != nil {
		t.Fatal(err)
	}
	capture, err := json.Marshal(map[string]any{"method": "android-ax-bookends-v1", "source": contracts.NativeCaptureSource{SessionID: d.SessionID}, "peerTree": []contracts.UINode{}})
	if err != nil {
		t.Fatal(err)
	}
	observation := providers.RawObservation{SessionID: d.SessionID, AppContext: "dev.vilox.demo", CaptureSeq: "1", Tree: []contracts.UINode{}, TreeStructure: "hierarchical", Screenshot: screenshot.Bytes(), Viewport: map[string]any{"physicalSize": []int{1, 2}, "logicalSize": []int{1, 2}, "transform": []int{1, 0, 0, 1, 0, 0}, "orientation": "portrait"}, Capture: capture, Projection: "combined"}
	if err := providers.ValidateObservation(observation, d); err != nil {
		t.Fatal("invalid native transport fixture", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v2/hello":
			_ = json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, Platform: "android", Session: contracts.NativeExecutionStatus{SessionID: d.SessionID, State: "idle"}, Capabilities: map[string]contracts.Capability{}})
		case "/v2/observe":
			if !observationOK {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(observation)
		default:
			t.Error("unexpected native request", request.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestPreparationRetainsOneTransportAcrossAllStepsAndClosures(t *testing.T) {
	f := newPreparationFixture(t)
	if providers.BindingString(f.record, "androidTransportId") != "42" {
		t.Fatal("plan omitted its durable transport", f.record.BindingProof)
	}
	f.mark(t, "reassigned")
	for i, step := range f.record.Steps {
		if step.Kind == "native_connect" {
			server := nativePreparationEndpoint(t, f.record, true)
			f.provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
				return providers.NewAgent(server.URL)
			}
		}
		f.execute(t, i)
	}
	if f.read(t, "uploaded") != "isolated frozen APK" {
		t.Fatal("install-write did not deliver the original APK")
	}
	if !strings.Contains(f.read(t, "commands"), "exec am instrument --user '0' -e androidUserId '0' -e viloxPreparationId 'prepare_owned' -e viloxDebugTarget '192.0.2.22:5555' -w -r dev.vilox.mobile/.ViloxInstrumentation\n") {
		t.Fatal("instrumentation did not retain its selected Android user", f.read(t, "commands"))
	}
	for _, kind := range []string{"android_native_process", "android_app_command", "package_install_session", "native_launcher", "native_transport"} {
		resource := contracts.ResourceClosure{OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Kind: kind}
		if proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, resource); err != nil || proof == "" {
			t.Fatal("owned closure failed", kind, proof, err)
		}
	}
	f.assertPinned(t)
	for _, effect := range []string{"create\n", "write\n", "commit\n", "bootstrap\n", "app_command\n", "stop\n"} {
		if strings.Count(f.read(t, "effects"), effect) != 1 {
			t.Fatal("missing or replayed preparation effect", effect, f.read(t, "effects"))
		}
	}
}

func TestPreparationRetiredTransportCannotWriteAfterTheFinalIdentityCheck(t *testing.T) {
	for _, kind := range []string{"install_create", "install_write", "install_commit", "bootstrap", "forward", "launch"} {
		t.Run(kind, func(t *testing.T) {
			f := newPreparationFixture(t)
			f.execute(t, 0)
			f.record.BindingProof["artifactSnapshot"] = f.artifact
			f.record.BindingProof["installSessionId"] = "73"
			f.record.BindingProof["forwardPort"] = 24444
			f.mark(t, "reassigned")
			f.mark(t, "retire-after-check")
			for i, step := range f.record.Steps {
				if step.Kind != kind {
					continue
				}
				_, err := f.provider.ExecutePreparation(context.Background(), f.record, i)
				if err == nil {
					t.Fatal("retired transport accepted preparation step")
				}
				break
			}
			if effects := f.read(t, "effects"); effects != "" {
				t.Fatal("address replacement received a preparation mutation", effects)
			}
			f.assertPinned(t)
		})
	}
}

func TestPreparationDoesNotUpgradeMissingOrMalformedTransportBindings(t *testing.T) {
	for _, id := range []string{"", "0", "-1", "01", "42 extra", "18446744073709551616"} {
		t.Run(id, func(t *testing.T) {
			f := newPreparationFixture(t)
			f.record.BindingProof["androidTransportId"] = id
			for i, step := range f.record.Steps {
				if step.Kind == "install_create" {
					if _, err := f.provider.ExecutePreparation(context.Background(), f.record, i); err == nil {
						t.Fatal("missing transport was inferred from its address")
					}
				}
			}
			if f.read(t, "effects") != "" {
				t.Fatal("invalid transport caused a mutation")
			}
			f.assertPinned(t)
		})
	}
}

func TestPreparationConnectionFailureReadsDiagnosticsThroughOriginalTransport(t *testing.T) {
	f := newPreparationFixture(t)
	f.execute(t, 0)
	f.provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
		return nil, errors.New("native transport unavailable")
	}
	f.mark(t, "reassigned")
	result, err := f.provider.ExecutePreparation(context.Background(), f.record, len(f.record.Steps)-1)
	if err == nil || !strings.Contains(providers.BindingString(contracts.PreparationRecord{BindingProof: result.Binding}, "nativeDiagnostic"), "preparationId="+f.record.PreparationID) {
		t.Fatal("connection failure lost its pinned diagnostic", result, err)
	}
	f.assertPinned(t)
}

func TestPreparationConnectFailureStillClosesItsBootstrapOwnedProcess(t *testing.T) {
	f := newPreparationFixture(t)
	for i, step := range f.record.Steps {
		if step.Kind == "native_connect" {
			break
		}
		f.execute(t, i)
	}
	f.provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
		return nil, errors.New("isolated native connection failure")
	}
	if _, err := f.provider.ExecutePreparation(context.Background(), f.record, len(f.record.Steps)-1); err == nil {
		t.Fatal("failed native connection became ready")
	}
	resource := contracts.ResourceClosure{OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Kind: "android_native_process"}
	proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, resource)
	if err != nil || proof != "owned-android-mobile-process-closed:"+f.record.PreparationID {
		t.Fatal("supplemental proof requirements blocked the original owned stop", proof, err, f.read(t, "commands"))
	}
	if strings.Count(f.read(t, "effects"), "stop\n") != 1 || strings.Contains(f.read(t, "commands"), "/stat") {
		t.Fatal("closure replayed stop or required process birth", f.read(t, "commands"))
	}
}

func newWirelessPreparationFixture(t *testing.T) preparationFixture {
	t.Helper()
	root := t.TempDir()
	body := `root=ROOT
printf '%s\n' "$*" >> "$root/commands"
if [ "$1" = forward ] && [ "$2" = --list ]; then
 if [ -f "$root/forward" ]; then cat "$root/forward"; fi; exit
fi
case "$1" in
 devices)
  if [ -f "$root/invalid-inventory" ]; then printf 'incomplete'; exit; fi
  printf 'List of devices attached\nusb-original device transport_id:41\n'
  if [ -f "$root/connected" ]; then
   if [ -f "$root/reassigned" ]; then printf '192.0.2.22:5555 device transport_id:99\n'; else printf '192.0.2.22:5555 device transport_id:42\n'; fi
  fi
  exit;;
 connect)
  [ "$2" = 192.0.2.22:5555 ] || exit 20
  printf 'connect\n' >> "$root/effects"; touch "$root/connected"
  printf 'connected to 192.0.2.22:5555\n'; exit;;
 disconnect) printf 'UNSAFE DISCONNECT\n' >> "$root/effects"; exit;;
esac
[ "$1" = -t ] || exit 21
[ "$2" = 41 ] || [ "$2" = 42 ] || exit 22
if [ "$2" = 42 ] && [ -f "$root/retired" ]; then exit 23; fi
case "$3" in
 forward)
  case "$4" in
   --no-rebind) printf 'forward\n' >> "$root/effects"; printf '192.0.2.22:5555 %s %s\n' "$5" "$6" > "$root/forward";;
   --list) if [ -f "$root/forward" ]; then cat "$root/forward"; fi;;
   --remove) printf 'remove\n' >> "$root/effects"; rm "$root/forward";;
   *) exit 24;;
  esac;;
 shell)
  case "$4" in
   *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
   *"'getprop' 'ro.serialno'"*)
    if [ "$2" = 42 ] && [ -f "$root/changed" ]; then printf 'OTHER_DEVICE\n'; else printf 'ANDROID123456\n'; fi;;
   *"'/proc/sys/kernel/random/boot_id'"*)
    if [ "$2" = 42 ] && [ -f "$root/rebooted" ]; then printf '654b2e40-d280-4cca-834e-bb9e10fef003\n'; else printf '694229a4-f7cb-4da6-a088-ec698982d232\n'; fi;;
   *"'get-current-user'"*)
    if [ "$2" = 42 ] && [ -f "$root/other-user" ]; then printf '1\n'; else printf '0\n'; fi
    if [ "$2" = 42 ] && [ -f "$root/retire-after-check" ]; then touch "$root/retired"; rm "$root/retire-after-check"; fi;;
   *) exit 25;;
  esac;;
 *) exit 26;;
esac
`
	body = strings.ReplaceAll(body, "ROOT", shellWord(root))
	registry := providers.NewRegistry()
	registry.Root = filepath.Join(root, "state")
	p := New(androidFakeTool(t, body), registry)
	r, _, _ := processPreparation()
	r.Kind, r.BaseDevice = "wireless", r.CandidateDevice
	r.BaseDevice.DebugTarget, r.BaseDevice.Epoch = "usb-original", "1"
	r.BaseDevice.Capabilities = map[string]contracts.Capability{}
	r.BindingProof, r.Parameters, r.Steps, r.Resources = map[string]any{}, map[string]any{"address": "192.0.2.22:5555"}, nil, nil
	r, err := p.PlanPreparation(context.Background(), r, providers.Preparation{})
	if err != nil {
		t.Fatal(err)
	}
	return preparationFixture{provider: p, record: r, root: root, log: filepath.Join(root, "commands")}
}

func TestWirelessConnectUsesDirectNativeServiceWithoutHostForward(t *testing.T) {
	f := newWirelessPreparationFixture(t)
	if providers.BindingString(f.record, "androidTransportId") != "" {
		t.Fatal("wireless plan claimed a not-yet-connected transport")
	}
	for i, step := range f.record.Steps {
		if step.Kind == "wireless_native" {
			server := nativePreparationEndpoint(t, f.record, true)
			f.provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
				return providers.NewAgent(server.URL)
			}
		}
		f.execute(t, i)
	}
	if f.record.BaseDevice.DebugTarget != "usb-original" || providers.BindingString(f.record, "debugTarget") != "192.0.2.22:5555" || providers.BindingString(f.record, "androidTransportId") != "42" || f.record.CandidateDevice.DebugTarget != "192.0.2.22:5555" {
		t.Fatal("wireless transport rewrote original hardware/carrier or lost its own binding", f.record)
	}
	commands := f.read(t, "commands")
	if strings.Contains(commands, "-s ") || strings.Count(commands, "devices -l\n") != 3 {
		t.Fatal("wireless execution reselected its address after connection", commands)
	}
	if effects := f.read(t, "effects"); effects != "connect\n" {
		t.Fatal("wireless effects were missing or replayed", effects)
	}
}

func TestWirelessConnectRefusesAnotherHardwareOrUser(t *testing.T) {
	for _, mode := range []string{"changed", "other-user"} {
		t.Run(mode, func(t *testing.T) {
			f := newWirelessPreparationFixture(t)
			f.mark(t, mode)
			for i, step := range f.record.Steps {
				if step.Kind == "wireless_connect" {
					result, err := f.provider.ExecutePreparation(context.Background(), f.record, i)
					if err == nil || result.Binding["androidTransportId"] != nil {
						t.Fatal("unconfirmed wireless transport was published", result, err)
					}
				}
			}
			if f.read(t, "effects") != "connect\n" {
				t.Fatal("identity refusal dispatched a follow-up effect", f.read(t, "effects"))
			}
		})
	}
}

func TestWirelessNativeCannotUseRetiredTransport(t *testing.T) {
	f := newWirelessPreparationFixture(t)
	for i, step := range f.record.Steps {
		if step.Kind == "wireless_native" {
			f.mark(t, "reassigned")
			f.mark(t, "retire-after-check")
			if _, err := f.provider.ExecutePreparation(context.Background(), f.record, i); err == nil {
				t.Fatal("retired wireless transport reached the native executor")
			}
			break
		}
		f.execute(t, i)
	}
	if effects := f.read(t, "effects"); effects != "connect\n" {
		t.Fatal("reassigned address was mutated", effects)
	}
	if strings.Contains(f.read(t, "commands"), "-s ") {
		t.Fatal("wireless attachment fell back to the address")
	}
}

func TestWirelessConnectionClosureOnlyProvesOriginalTransportAbsence(t *testing.T) {
	for _, mode := range []string{"original-present", "address-reassigned", "already-absent", "invalid-inventory"} {
		t.Run(mode, func(t *testing.T) {
			f := newWirelessPreparationFixture(t)
			for i, step := range f.record.Steps {
				if step.Kind == "wireless_native" {
					break
				}
				f.execute(t, i)
			}
			switch mode {
			case "address-reassigned":
				f.mark(t, "reassigned")
			case "already-absent":
				if err := os.Remove(filepath.Join(f.root, "connected")); err != nil {
					t.Fatal(err)
				}
			case "invalid-inventory":
				f.mark(t, "invalid-inventory")
			}
			resource := contracts.ResourceClosure{OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Kind: "wireless_connection"}
			proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, resource)
			absent := mode == "address-reassigned" || mode == "already-absent"
			if absent && (err != nil || proof != "owned-adb-transport-absent:42") || !absent && (err == nil || proof != "") {
				t.Fatal("address-level state substituted for original transport closure", mode, proof, err)
			}
			if mode == "original-present" && err.Error() != "ANDROID_WIRELESS_DISCONNECT_TRANSPORT_UNSUPPORTED" {
				t.Fatal("unsupported atomic disconnect was concealed", err)
			}
			if f.read(t, "effects") != "connect\n" || strings.Contains(f.read(t, "commands"), "disconnect") {
				t.Fatal("closing a wireless record sent an address-level disconnect")
			}
		})
	}
}

func TestNativeConfigurationDoesNotRebindThePhoneBootCycle(t *testing.T) {
	f := newPreparationFixture(t)
	// Planning retains the producer's boot for its launch/retirement proof.
	// Configuration and transport reattachment must not depend on that boot.
	plannedCommands := f.read(t, "commands")
	if providers.BindingString(f.record, "androidNativeBootIdentity") != testBoot || strings.Count(plannedCommands, "boot_id") != 1 {
		t.Fatal("planning did not retain the original native producer boot", plannedCommands)
	}
	f.mark(t, "rebooted")
	f.record.BaseDevice.BootIdentity = testBoot
	f.record.BindingProof["androidInstallBootIdentity"] = testBoot
	if _, err := f.provider.verifiedPreparationTransport(context.Background(), f.record); err != nil {
		t.Fatal("normal native preparation depended on installer/old boot", err)
	}
	for i, step := range f.record.Steps {
		if step.Kind == "configure" {
			f.execute(t, i)
		}
	}
	configurationCommands := strings.TrimPrefix(f.read(t, "commands"), plannedCommands)
	if strings.Contains(configurationCommands, "boot_id") {
		t.Fatal("native configuration queried the phone boot cycle", configurationCommands)
	}
	if len(f.read(t, "effects")) != 0 {
		t.Fatal("configuration preparation dispatched device input")
	}
}
