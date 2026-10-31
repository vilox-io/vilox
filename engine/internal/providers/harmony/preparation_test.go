package harmony

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testUDID = "F29CEBEA4554A90D36126426FBDB00569FE3C4C9A21C93A4337670571F97BF0D"

func fakeTool(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hdc")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoveryAnchorsBothCarriersToOneHardwareIdentity(t *testing.T) {
	tool := fakeTool(t, "if [ \"$1\" = list ]; then printf 'usb-key\\tUSB\\tConnected\\tlocalhost\\n192.0.2.1:5555\\tTCP\\tConnected\\tlocalhost\\n'; else printf 'udid of current device is :\\n"+testUDID+"\\n'; fi\n")
	p := New(tool, nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{})
	devices, err := p.Discover(context.Background())
	if err != nil || len(devices.Devices) != 2 {
		t.Fatalf("discovery: %v %#v", err, devices)
	}
	for _, d := range devices.Devices {
		if d.PlatformIdentityRef != "harmony:"+testUDID {
			t.Fatalf("carrier became hardware: %#v", d)
		}
	}
	if devices.Devices[0].DebugTarget != "usb-key" || devices.Devices[1].DebugTarget != "192.0.2.1:5555" {
		t.Fatalf("explicit carriers lost: %#v", devices)
	}
}

func TestDiscoveryRefusesUnconfirmedHardware(t *testing.T) {
	tool := fakeTool(t, "if [ \"$1\" = list ]; then printf 'usb-key\\tUSB\\tConnected\\tlocalhost\\n'; else printf 'permission denied\\n'; fi\n")
	p := New(tool, nil)
	p.emulatorTool = emulatorInventoryTool(t, []any{})
	if devices, err := p.Discover(context.Background()); err != nil || len(devices.Devices) != 0 || len(devices.Failures) != 1 {
		t.Fatalf("invented hardware identity: %v %#v", err, devices)
	}
}

func ownedPreparation() contracts.PreparationRecord {
	return contracts.PreparationRecord{
		PreparationID: "prepare_cccccccccccccccccccccccccccccccc", DeviceID: "device_test",
		BaseDevice:   contracts.Device{Platform: "harmony", PlatformIdentityRef: "harmony:" + testUDID, DebugTarget: "usb-key"},
		BindingProof: map[string]any{"harmonyUDID": testUDID, "harmonyRunnerBundle": "dev.vilox.mobile"},
		Steps:        []contracts.PreparationStep{{Kind: "install", State: "completed"}, {Kind: "install_test", State: "completed"}},
	}
}

func TestPreparationIdentityDistinguishesUnavailableFromDifferentHardware(t *testing.T) {
	for _, tc := range []struct{ name, response, want string }{
		{"unavailable", "exit 9", "HARMONY_DEBUG_CARRIER_IDENTITY_UNCONFIRMED"},
		{"different", "printf '" + strings.Repeat("A", 64) + "\\n'", "HARMONY_DEBUG_CARRIER_IDENTITY_CHANGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(fakeTool(t, tc.response), nil)
			err := p.verifyPreparationIdentity(context.Background(), ownedPreparation())
			if err == nil || err.Error() != tc.want || !slices.Contains(providers.FailureCodes(err), tc.want) {
				t.Fatal(err, providers.FailureCodes(err))
			}
		})
	}
}

func TestNativeProcessClosureRequiresDeviceInstallAndPlatformProof(t *testing.T) {
	tool := fakeTool(t, "case \"$4\" in *\"'bm' 'get' '--udid'\"*) printf '"+testUDID+"\\n';; *\"'aa' 'force-stop' 'dev.vilox.mobile'\"*) printf 'force stop process successfully.\\n';; *\"'ps'\"*) printf ' PID NAME\\n 123 hdcd\\n';; *) exit 9;; esac\n")
	p := New(tool, &providers.AgentRegistry{})
	r := ownedPreparation()
	if proof, err := p.closeOwnedNativeProcess(context.Background(), r); err != nil || proof != "owned-harmony-test-process-closed:prepare_cccccccccccccccccccccccccccccccc" {
		t.Fatalf("closure: %q %v", proof, err)
	}
	r.Steps[0].State = "unknown"
	if _, err := p.closeOwnedNativeProcess(context.Background(), r); err == nil {
		t.Fatal("unknown installation granted ownership")
	}
	r = ownedPreparation()
	r.BindingProof["harmonyUDID"] = strings.Repeat("A", 64)
	if _, err := p.closeOwnedNativeProcess(context.Background(), r); err == nil {
		t.Fatal("changed carrier granted force-stop ownership")
	}
}

func TestNativeProcessClosureRetainsPresentDeviceProcess(t *testing.T) {
	tool := fakeTool(t, "case \"$4\" in *\"'bm'\"*) printf '"+testUDID+"\\n';; *\"'aa'\"*) printf 'force stop process successfully.\\n';; *\"'ps'\"*) printf ' PID NAME\\n 123 dev.vilox.mobile\\n';; *) exit 9;; esac\n")
	if _, err := New(tool, nil).closeOwnedNativeProcess(context.Background(), ownedPreparation()); err == nil {
		t.Fatal("platform ACK replaced actual process closure")
	}
}

func TestInstallReceiptRequiresExplicitToolMessage(t *testing.T) {
	for _, output := range []string{
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully.\n",
		"[Info]App install path:/tmp/a.hap, queuesize:0, msg:install bundle successfully.]\n",
		// daemon_app.cpp AsyncInstallFinish maps the bm newline to an ASCII space.
		"[Info]App install path:/tmp/a.hap msg:" + strings.ReplaceAll("install bundle successfully.\n", "\n", " ") + "\r\nAppMod finish\r\n",
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully. \t\n",
		"[Info]App install path:/tmp/a.hap msg:install bundle successfully. \t] \t\r\n",
	} {
		if !installComplete([]byte(output)) {
			t.Fatalf("rejected official HDC receipt %q", output)
		}
	}
	for _, output := range []string{
		"success",
		"AppMod finish\n",
		"error: unsuccessful",
		"App install path:/tmp/success.hap msg:failed",
		"msg:install bundle successfully.but then failed",
		"msg:install bundle successfully. \t[Fail]later failure\n",
		"msg:install bundle successfully. ]]\n",
		"msg:install bundle successfully.\v\n",
		"msg:install bundle successfully.\f\n",
		"msg:install bundle successfully.\u00a0\n",
	} {
		if installComplete([]byte(output)) {
			t.Fatalf("accepted unconfirmed receipt %q", output)
		}
	}
}

func TestBareResetRequiresDurableSourceBeforeUninstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "different.hap")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, err := z.Create("module.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte(`{"app":{"bundleName":"dev.vilox.other"},"module":{"name":"entry","type":"entry"}}`))
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	// No tool exists: if preflight dispatches any command this error differs.
	p := New(filepath.Join(t.TempDir(), "not-present"), nil)
	_, err = p.Reset(context.Background(), ownedPreparation().BaseDevice, providers.ResetRequest{Mode: "reinstall", App: "dev.vilox.fixture", Artifact: path})
	if err == nil || err.Error() != "HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED" {
		t.Fatalf("replacement was not checked before destructive reset: %v", err)
	}
}

func bridgeELFFixture(machine uint16) []byte {
	raw := make([]byte, 64)
	copy(raw, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(raw[16:], 3)
	binary.LittleEndian.PutUint16(raw[18:], machine)
	binary.LittleEndian.PutUint32(raw[20:], 1)
	binary.LittleEndian.PutUint16(raw[52:], 64)
	return append(raw, append([]byte(contracts.NativeSourceHashes["harmony"]), 0)...)
}
func addBridgeFixture(t *testing.T, z *zip.Writer) {
	t.Helper()
	for architecture, machine := range map[string]uint16{"arm64": 183, "x86_64": 62} {
		w, e := z.Create("resources/rawfile/vilox-uitest-bridge-" + architecture + ".so")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(bridgeELFFixture(machine)); e != nil {
			t.Fatal(e)
		}
	}
}
func preparationHAP(t *testing.T, module, kind string, minimum int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "artifact.hap")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, err := z.Create("module.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(entry).Encode(map[string]any{
		"app":    map[string]any{"bundleName": "dev.vilox.mobile", "minAPIVersion": minimum, "compileSdkType": "HarmonyOS"},
		"module": map[string]string{"name": module, "type": kind},
	}); err != nil {
		t.Fatal(err)
	}
	addBridgeFixture(t, z)
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func preparationTool(t *testing.T) string {
	t.Helper()
	return fakeTool(t, "case \"$4\" in \"'uname' '-m'\") printf 'aarch64\\n';; \"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';; \"'param' 'get' 'const.ohos.apiversion'\") printf '23\\n';; \"'param' 'get' 'const.product.os.dist.apiversion'\") printf '60100\\n';; *) exit 9;; esac\n")
}

func TestPreparationDeclaresEveryRemoteProducerBeforeDispatch(t *testing.T) {
	tool := preparationTool(t)
	registry := &providers.AgentRegistry{InstanceID: "host_test", Workspace: func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{Apps: map[string]string{"harmony": "dev.vilox.fixture"}}, nil
	}}
	r := ownedPreparation()
	r.BaseDevice.DeviceID = r.DeviceID
	r.Kind = "native"
	r.State = "preparing"
	r.StudioInstance = "host_test"
	r.Parameters = map[string]any{}
	r.Steps = []contracts.PreparationStep{}
	plan, err := New(tool, registry).PlanPreparation(context.Background(), r, providers.Preparation{WorkspaceID: "workspace_test", Artifact: preparationHAP(t, "entry", "entry", 60100023), TestArtifact: preparationHAP(t, "entry_test", "feature", 60100023)})
	if err != nil {
		t.Fatal(err)
	}
	if err = lifecycle.Validate(plan); err != nil {
		t.Fatal(err)
	}
	positions := map[string]int{}
	for index, step := range plan.Steps {
		positions[step.Kind] = index
	}
	if positions["install_source"]+1 != positions["install"] || positions["install_test_source"]+1 != positions["install_test"] {
		t.Fatal("installation effect lacks its own prior source checkpoint", positions)
	}
	for _, kind := range []string{"harmony_main_install_source", "harmony_test_install_source", "harmony_main_installation", "harmony_test_installation", "harmony_native_process", "harmony_uitest_material", "harmony_uitest_forward", "harmony_uitest_process"} {
		count := 0
		for _, resource := range plan.Resources {
			if resource.Kind == kind {
				count++
				if !resource.Critical || resource.Status != "pending" || resource.OwnerID != plan.PreparationID {
					t.Fatalf("unowned producer %#v", resource)
				}
			}
		}
		if count != 1 {
			t.Fatalf("producer %s not declared exactly once: %d", kind, count)
		}
	}
}

func TestPublicAPI26PreparationDoesNotRequireOrStartExtractedExtension(t *testing.T) {
	tool := fakeTool(t, "case \"$4\" in \"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';; \"'param' 'get' 'const.ohos.apiversion'\") printf '26\\n';; \"'param' 'get' 'const.product.os.dist.apiversion'\") printf '60100\\n';; *) exit 9;; esac\n")
	registry := &providers.AgentRegistry{InstanceID: "host_test", Workspace: func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{Apps: map[string]string{"harmony": "dev.vilox.fixture"}}, nil
	}}
	r := ownedPreparation()
	r.BaseDevice.DeviceID = r.DeviceID
	r.Kind, r.State, r.StudioInstance = "native", "preparing", "host_test"
	r.Parameters = map[string]any{}
	r.Steps = nil
	main := preparationHAP(t, "entry", "entry", 60100023)
	// A modern HAP need not contain any executable bridge material. Architecture
	// queries are deliberately absent from this tool's allowed command set.
	original, err := zip.OpenReader(main)
	if err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(t.TempDir(), "public-only.hap")
	f, err := os.Create(clean)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for _, entry := range original.File {
		if strings.Contains(entry.Name, "vilox-uitest-bridge") {
			continue
		}
		if err := w.Copy(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	plan, err := New(tool, registry).PlanPreparation(context.Background(), r, providers.Preparation{WorkspaceID: "workspace_test", Artifact: clean, TestArtifact: preparationHAP(t, "entry_test", "feature", 60100023)})
	if err != nil {
		t.Fatal(err)
	}
	if err := lifecycle.Validate(plan); err != nil {
		t.Fatal(err)
	}
	if providers.BindingString(plan, "harmonyUiTestBackend") != "public-api26" {
		t.Fatal(plan.BindingProof)
	}
	for _, step := range plan.Steps {
		if strings.HasPrefix(step.Kind, "uitest_") {
			t.Fatalf("unexpected extracted bridge step: %#v", step)
		}
	}
	for _, resource := range plan.Resources {
		if strings.HasPrefix(resource.Kind, "harmony_uitest_") {
			t.Fatalf("unexpected bridge producer: %#v", resource)
		}
	}
}

func TestPreparationRejectsEitherIncompatibleProductBeforeDeclaringEffects(t *testing.T) {
	for _, test := range []struct {
		name         string
		main, runner int
		code         string
	}{
		{"main distribution", 60101024, 60100023, "HAP_MIN_DISTRIBUTION_NOT_SUPPORTED"},
		{"test distribution", 60100023, 60101024, "HAP_MIN_DISTRIBUTION_NOT_SUPPORTED"},
		{"test API", 60100023, 60100024, "HAP_MIN_API_NOT_SUPPORTED"},
		{"missing minimum", 0, 60100023, "HAP_MIN_API_UNCONFIRMED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			registry := &providers.AgentRegistry{Workspace: func(context.Context, string) (contracts.Workspace, error) {
				return contracts.Workspace{Apps: map[string]string{"harmony": "dev.vilox.demo"}}, nil
			}}
			r := ownedPreparation()
			r.Parameters = map[string]any{}
			r.Steps = nil
			plan, err := New(preparationTool(t), registry).PlanPreparation(context.Background(), r, providers.Preparation{
				WorkspaceID: "workspace_test", Artifact: preparationHAP(t, "entry", "entry", test.main),
				TestArtifact: preparationHAP(t, "entry_test", "feature", test.runner),
			})
			if err == nil || err.Error() != test.code || len(plan.Steps) != 0 || len(plan.Resources) != 0 {
				t.Fatalf("incompatible install was planned: %v %#v", err, plan)
			}
		})
	}
}

func TestUnknownInstallationCannotCloseFromHostProcessAbsence(t *testing.T) {
	r := ownedPreparation()
	resource := contracts.ResourceClosure{OwnerID: r.PreparationID, DeviceID: r.DeviceID, Kind: "harmony_main_installation"}
	if _, err := New("not-present", nil).ClosePreparationResource(context.Background(), r, resource); err == nil || err.Error() != "HARMONY_INSTALL_ORIGINAL_SOURCE_NOT_RECORDED" {
		t.Fatalf("unknown package manager effect was erased: %v", err)
	}
}
