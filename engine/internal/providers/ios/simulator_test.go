package ios

import (
	"archive/zip"
	"context"
	"debug/macho"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const simulatorID = "C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4"

func simDevice() contracts.Device {
	return contracts.Device{DeviceID: "device", Platform: "ios", Kind: "simulator", PlatformIdentityRef: providers.IOSSimulatorPrefix + simulatorID, DebugTarget: simulatorID, Architectures: []string{"arm64"}, OSVersion: "27.0"}
}

func writeBundle(t *testing.T, path, id, platform string, machoPlatform uint32, cpu macho.Cpu) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	executable := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	sdk := "iphonesimulator"
	if platform == "iPhoneOS" {
		sdk = "iphoneos"
	}
	plist := fmt.Sprintf(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string><key>CFBundleExecutable</key><string>%s</string><key>CFBundleSupportedPlatforms</key><array><string>%s</string></array><key>DTPlatformName</key><string>%s</string></dict></plist>`, id, executable, platform, sdk)
	if err := os.WriteFile(filepath.Join(path, "Info.plist"), []byte(plist), 0600); err != nil {
		t.Fatal(err)
	}
	fields := []uint32{0xfeedfacf, uint32(cpu), 0, 2, 1, 24, 0, 0, 0x32, 24, machoPlatform, 17 << 16, 27 << 16, 0}
	raw := make([]byte, len(fields)*4)
	for i, value := range fields {
		binary.LittleEndian.PutUint32(raw[i*4:], value)
	}
	if err := os.WriteFile(filepath.Join(path, executable), raw, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(path, executable)
}

func archiveBundle(t *testing.T, bundle string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.ipa")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(out)
	err = filepath.WalkDir(bundle, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(bundle, path)
		header.Name = "Payload/" + filepath.Base(bundle) + "/" + filepath.ToSlash(relative)
		target, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = target.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallArtifactRequiresKindInfoSDKMachOPlatformAndABI(t *testing.T) {
	p := New("unused", nil)
	p.signTool = metadataSignatureTool(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, plist string
		platform    uint32
		cpu         macho.Cpu
		alter       func(*contracts.Device)
		valid       bool
	}{
		{name: "simulator", plist: "iPhoneSimulator", platform: 7, cpu: macho.CpuArm64, valid: true},
		{name: "physical SDK in simulator", plist: "iPhoneOS", platform: 2, cpu: macho.CpuArm64},
		{name: "physical MachO disguised by Info", plist: "iPhoneSimulator", platform: 2, cpu: macho.CpuArm64},
		{name: "wrong ABI", plist: "iPhoneSimulator", platform: 7, cpu: macho.CpuAmd64},
		{name: "unknown ABI", plist: "iPhoneSimulator", platform: 7, cpu: macho.CpuArm64, alter: func(d *contracts.Device) { d.Architectures = nil }},
		{name: "unknown kind", plist: "iPhoneSimulator", platform: 7, cpu: macho.CpuArm64, alter: func(d *contracts.Device) { d.Kind = "unknown" }},
		{name: "sim SDK on physical", plist: "iPhoneSimulator", platform: 7, cpu: macho.CpuArm64, alter: func(d *contracts.Device) {
			d.Kind = "physical"
			d.PlatformIdentityRef = "ios:physical"
			d.DebugTarget = "physical"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := simDevice()
			if tc.alter != nil {
				tc.alter(&d)
			}
			bundle := filepath.Join(t.TempDir(), "Demo.app")
			writeBundle(t, bundle, "dev.vilox.demo", tc.plist, tc.platform, tc.cpu)
			err := p.ValidateInstallArtifact(ctx, d, "dev.vilox.demo", archiveBundle(t, bundle))
			if (err == nil) != tc.valid {
				t.Fatal(tc.name, err)
			}
		})
	}
}

// These synthetic Mach-O fixtures exercise metadata and SDK/ABI admission.
// Signature semantics use actual compiler products and codesign below.
func metadataSignatureTool(t *testing.T) string {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "metadata-only-codesign")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n[ \"$1 $2 $3\" = '--verify --deep --strict' ] && [ \"$#\" = 4 ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestSimulatorRequiresVerifiedLocalSignatureAndPhysicalRequiresDevelopmentIdentity(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("actual Apple codesign fixture requires macOS and installed iOS SDKs")
	}
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "main.c")
	if err := os.WriteFile(source, []byte("int main(void) { return 0; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := New("xcrun", nil)
	for _, kind := range []string{"simulator", "physical"} {
		sdk, target, platform := "iphonesimulator", "arm64-apple-ios17.0-simulator", "iPhoneSimulator"
		d := simDevice()
		if kind == "physical" {
			sdk, target, platform = "iphoneos", "arm64-apple-ios17.0", "iPhoneOS"
			d.Kind, d.PlatformIdentityRef, d.DebugTarget = "physical", "ios:physical", "physical"
		}
		bundle := filepath.Join(root, kind, "Demo.app")
		if err := os.MkdirAll(bundle, 0700); err != nil {
			t.Fatal(err)
		}
		sdkPath, err := providers.Run(ctx, providers.Command{Tool: "xcrun", Args: []string{"--sdk", sdk, "--show-sdk-path"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := providers.Run(ctx, providers.Command{Tool: "xcrun", Args: []string{"--sdk", sdk, "clang", "-target", target, "-isysroot", strings.TrimSpace(string(sdkPath)), "-o", filepath.Join(bundle, "Demo"), source}}); err != nil {
			t.Fatal(err)
		}
		plist := fmt.Sprintf(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>dev.vilox.demo</string><key>CFBundleExecutable</key><string>Demo</string><key>CFBundlePackageType</key><string>APPL</string><key>MinimumOSVersion</key><string>17.0</string><key>CFBundleSupportedPlatforms</key><array><string>%s</string></array><key>DTPlatformName</key><string>%s</string></dict></plist>`, platform, sdk)
		if err := os.WriteFile(filepath.Join(bundle, "Info.plist"), []byte(plist), 0600); err != nil {
			t.Fatal(err)
		}
		// The linker may create a code directory by default on arm64. Remove
		// it explicitly so the unsigned-negative case tests real absent signing.
		if _, err := providers.Run(ctx, providers.Command{Tool: "codesign", Args: []string{"--remove-signature", bundle}}); err != nil {
			t.Fatal(err)
		}
		if err := p.ValidateInstallArtifact(ctx, d, "dev.vilox.demo", archiveBundle(t, bundle)); err == nil {
			t.Fatal("unsigned product accepted", kind)
		}
		if _, err := providers.Run(ctx, providers.Command{Tool: "codesign", Args: []string{"--force", "--sign", "-", bundle}}); err != nil {
			t.Fatal(err)
		}
		err = p.ValidateInstallArtifact(ctx, d, "dev.vilox.demo", archiveBundle(t, bundle))
		if kind == "simulator" && err != nil {
			t.Fatal("local adhoc simulator product required a team/profile", err)
		}
		if kind == "simulator" {
			if err := os.WriteFile(filepath.Join(bundle, "Info.plist"), []byte(plist+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := p.ValidateInstallArtifact(ctx, d, "dev.vilox.demo", archiveBundle(t, bundle)); err == nil || err.Error() != "IOS_SIMULATOR_SIGNATURE_UNVERIFIED" {
				t.Fatal("metadata changed after signing was accepted", err)
			}
		}
		if kind == "physical" && (err == nil || err.Error() != "IOS_DEVELOPMENT_SIGNATURE_REQUIRED") {
			t.Fatal("physical adhoc product bypassed development identity", err)
		}
	}
}

func TestPhysicalArtifactRejectsMissingDevelopmentSignatureBeforeMutation(t *testing.T) {
	d := simDevice()
	d.Kind = "physical"
	d.PlatformIdentityRef = "ios:physical"
	d.DebugTarget = "physical"
	bundle := filepath.Join(t.TempDir(), "Demo.app")
	writeBundle(t, bundle, "dev.vilox.demo", "iPhoneOS", 2, macho.CpuArm64)
	p := New("unused", nil)
	if err := p.ValidateInstallArtifact(context.Background(), d, "dev.vilox.demo", archiveBundle(t, bundle)); err == nil {
		t.Fatal("unsigned physical product accepted")
	}
}

func simulatorTool(t *testing.T, root string) string {
	t.Helper()
	tool := filepath.Join(root, "xcrun")
	inventory := map[string]any{"devices": map[string]any{"com.apple.CoreSimulator.SimRuntime.iOS-27-0": []any{map[string]any{"udid": simulatorID, "name": "iPhone18Pro", "isAvailable": true, "state": "Booted"}}}}
	raw, _ := json.Marshal(inventory)
	os.WriteFile(filepath.Join(root, "simulators.json"), raw, 0600)
	os.WriteFile(filepath.Join(root, "processes.txt"), []byte("PID\tStatus\tLabel\n"), 0600)
	script := `#!/bin/sh
cd -- "$(dirname -- "$0")" || exit 1
printf '%s\n' "$*" >> commands
case "$1 $2" in
 "simctl list") cat simulators.json ;;
 "simctl spawn") [ "$3" = '` + simulatorID + `' ] || exit 2; cat processes.txt ;;
 "simctl get_app_container") [ "$3" = '` + simulatorID + `' ] || exit 2; cat container.txt ;;
 "simctl terminate") [ "$3" = '` + simulatorID + `' ] && [ "$4" = dev.vilox.automation.xctrunner ] || exit 2; printf 'PID\tStatus\tLabel\n' > processes.txt ;;
 *) exit 3 ;;
esac
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func prepFixture(t *testing.T) (*Provider, contracts.PreparationRecord, providers.Preparation, string) {
	t.Helper()
	root := t.TempDir()
	tool := simulatorTool(t, root)
	registry := providers.NewRegistry()
	registry.Root = root
	registry.Workspace = func(context.Context, string) (contracts.Workspace, error) {
		return contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"ios": "dev.vilox.demo"}}, nil
	}
	products := filepath.Join(root, "products")
	runner := filepath.Join(products, "Debug-iphonesimulator", "ViloxAutomation-Runner.app")
	writeBundle(t, runner, runnerBundleID, "iPhoneSimulator", 7, macho.CpuArm64)
	writeBundle(t, filepath.Join(runner, "PlugIns", "ViloxAutomation.xctest"), "dev.vilox.automation", "iPhoneSimulator", 7, macho.CpuArm64)
	writeBundle(t, filepath.Join(products, "Debug-iphonesimulator", "ViloxMobile.app"), "dev.vilox.mobile", "iPhoneSimulator", 7, macho.CpuArm64)
	descriptor := filepath.Join(products, "simulator.xctestrun")
	config := map[string]any{"ViloxAutomation": map[string]any{"TestHostPath": "__TESTROOT__/Debug-iphonesimulator/ViloxAutomation-Runner.app", "TestBundlePath": "__TESTHOST__/PlugIns/ViloxAutomation.xctest", "UITargetAppPath": "__TESTROOT__/Debug-iphonesimulator/ViloxMobile.app"}}
	raw, _ := json.Marshal(config)
	if err := os.WriteFile(descriptor, raw, 0600); err != nil {
		t.Fatal(err)
	}
	record := contracts.PreparationRecord{PreparationID: "prepare", DeviceID: "device", WorkspaceID: "w", BaseDevice: simDevice(), Kind: "native", State: "preparing", StudioInstance: registry.InstanceID}
	p := New(tool, registry)
	p.signTool = metadataSignatureTool(t)
	return p, record, providers.Preparation{Artifact: descriptor, WorkspaceID: "w"}, root
}

func TestPreparationPinsSimulatorMaterialDestinationAndSeparateOwnedResources(t *testing.T) {
	p, record, prep, root := prepFixture(t)
	plan, err := p.PlanPreparation(context.Background(), record, prep)
	if err != nil {
		t.Fatal(err)
	}
	if providers.Parameter(plan, "destination") != "platform=iOS Simulator,id="+simulatorID {
		t.Fatal(plan.Parameters)
	}
	kinds := []string{}
	for _, resource := range plan.Resources {
		kinds = append(kinds, resource.Kind)
	}
	if strings.Join(kinds, ",") != "private_material,ios_simulator_process,native_launcher,native_transport" {
		t.Fatal(kinds)
	}
	result, err := p.ExecutePreparation(context.Background(), plan, 0)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, _ := result.Binding["endpoint"].(string)
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || strings.HasSuffix(endpoint, ":0") {
		t.Fatal(endpoint)
	}
	commands, _ := os.ReadFile(filepath.Join(root, "commands"))
	if strings.Contains(string(commands), "devicectl") || strings.Contains(string(commands), "install") {
		t.Fatal("preflight executed a different runtime or installation", string(commands))
	}
}

func TestPreparationRejectsExistingRunnerAndWrongSelectedUUID(t *testing.T) {
	p, record, prep, root := prepFixture(t)
	os.WriteFile(filepath.Join(root, "processes.txt"), []byte("PID\tStatus\tLabel\n77\t0\tUIKitApplication:dev.vilox.automation.xctrunner[fixture]\n"), 0600)
	if _, err := p.PlanPreparation(context.Background(), record, prep); err == nil {
		t.Fatal("existing producer overwritten")
	}
	record.BaseDevice.DebugTarget = "other"
	if _, err := p.PlanPreparation(context.Background(), record, prep); err == nil {
		t.Fatal("different simulator accepted")
	}
}

func TestWrongPlatformResetRejectsBeforeAnyUninstallCommand(t *testing.T) {
	root := t.TempDir()
	p := New(simulatorTool(t, root), nil)
	bundle := filepath.Join(t.TempDir(), "Demo.app")
	writeBundle(t, bundle, "dev.vilox.demo", "iPhoneOS", 2, macho.CpuArm64)
	receipt, err := p.ExecuteTool(context.Background(), simDevice(), contracts.NativeCommand{Operation: "reset", Params: map[string]any{"mode": "reinstall", "app": "dev.vilox.demo", "artifact": archiveBundle(t, bundle)}})
	if err != nil || receipt.Outcome != "rejected_before_effect" {
		t.Fatal(receipt, err)
	}
	if _, err := os.Stat(filepath.Join(root, "commands")); !os.IsNotExist(err) {
		t.Fatal("rejected reset invoked a device tool")
	}
}

func TestSimulatorRunnerClosureRequiresExactOwnerAndClosesOnlySelectedRunner(t *testing.T) {
	p, record, _, root := prepFixture(t)
	bundle := filepath.Join(root, "Devices", simulatorID, "data", "Containers", "Bundle", "Application", "installation", "ViloxAutomation-Runner.app")
	executable := writeBundle(t, bundle, runnerBundleID, "iPhoneSimulator", 7, macho.CpuArm64)
	record.Parameters = map[string]any{"runnerBundleId": runnerBundleID, "runnerExecutableName": "ViloxAutomation-Runner"}
	resource := contracts.ResourceClosure{ResourceID: "prepare:ios_simulator_process", Kind: "ios_simulator_process", OwnerScope: "studio", OwnerID: "prepare", DeviceID: "device"}
	record.Resources = []contracts.ResourceClosure{{ResourceID: "prepare:native_launcher", Kind: "native_launcher", OwnerScope: "studio", OwnerID: "prepare", DeviceID: "device", Status: "closed", ProofRef: "owned-launcher-exited"}, resource}
	record.Steps = []contracts.PreparationStep{{StepID: "prepare:launch", Kind: "launch", State: "completed", ResourceIDs: []string{resource.ResourceID, "prepare:native_launcher"}}}

	os.WriteFile(filepath.Join(root, "container.txt"), []byte(bundle+"\n"), 0600)
	os.WriteFile(filepath.Join(root, "processes.txt"), []byte("PID\tStatus\tLabel\n77\t0\tUIKitApplication:dev.vilox.automation.xctrunner[fixture]\n"), 0600)
	p.processTool = filepath.Join(root, "ps")
	script := "#!/bin/sh\nprintf '%s\\n' '77 " + executable + "'\n"
	os.WriteFile(p.processTool, []byte(script), 0700)
	record.Parameters["runnerExecutableName"] = "OtherExecutable"
	if _, err := p.ClosePreparationResource(context.Background(), record, resource); err == nil {
		t.Fatal("different process birth accepted")
	}
	commands, _ := os.ReadFile(filepath.Join(root, "commands"))
	if strings.Contains(string(commands), "simctl terminate") {
		t.Fatal("unconfirmed owner was terminated")
	}
	record.Parameters["runnerExecutableName"] = "ViloxAutomation-Runner"
	proof, err := p.ClosePreparationResource(context.Background(), record, resource)
	if err != nil || !strings.HasPrefix(proof, "owned-ios-simulator-runner-closed:") {
		t.Fatal(proof, err)
	}
	commands, _ = os.ReadFile(filepath.Join(root, "commands"))
	for _, line := range strings.Split(strings.TrimSpace(string(commands)), "\n") {
		if strings.Contains(line, "terminate") && line != "simctl terminate "+simulatorID+" "+runnerBundleID {
			t.Fatal("foreign target or App command", line)
		}
	}
	if _, err := p.Boot(context.Background(), simDevice()); err == nil {
		t.Fatal("Mac boot clock used as simulator boot proof")
	}
}

func TestSimulatorRunnerInventoryNeverTreatsQueuedOrMalformedJobAsClosed(t *testing.T) {
	if pid, scheduled, err := parseRunnerInventory([]byte("PID Status Label\n- 0 UIKitApplication:dev.vilox.automation.xctrunner[queued]\n")); err != nil || pid != "" || !scheduled {
		t.Fatal(pid, scheduled, err)
	}
	for _, raw := range []string{"", "PID Status Label\ninvalid\n", "PID Status Label\n1 0 UIKitApplication:dev.vilox.automation.xctrunner[a]\n2 0 UIKitApplication:dev.vilox.automation.xctrunner[b]\n"} {
		if _, _, err := parseRunnerInventory([]byte(raw)); err == nil {
			t.Fatal("unconfirmed process inventory accepted")
		}
	}
}
