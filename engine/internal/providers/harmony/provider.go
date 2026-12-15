package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Provider struct {
	*providers.PlatformProvider
	ExecutorArtifact     string
	ExecutorTestArtifact string
	// StateRoot is the Engine state directory. WLAN proxy ownership is
	// recorded next to netplane's ports.json so an explicit capture stop can
	// restore it after an Engine restart.
	StateRoot string
	// ToolFailure is an explicit provider-level availability result. Discovery
	// reports it beside healthy platforms instead of preventing Engine startup.
	ToolFailure    error
	emulatorTool   string
	processTool    string
	socketTool     string
	editorMu       sync.Mutex
	editorServices map[string]*editorCaptureService
	proxyMu        sync.Mutex
	proxyPorts     map[string]int
	wlanProxies    map[string]wlanProxyChange
	dumpMu         sync.Mutex
	dumpGates      map[string]chan struct{}
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "harmony", Tool: tool, Registry: r}, emulatorTool: "/Applications/DevEco-Studio.app/Contents/tools/emulator/Emulator", processTool: "/bin/ps", socketTool: "/usr/sbin/lsof", proxyPorts: map[string]int{}, wlanProxies: map[string]wlanProxyChange{}}
	if r != nil && r.Root != "" {
		// Registry.Root is <engine root>/preparation; proxy ownership belongs
		// to the Engine state root alongside netplane's ports.json.
		p.StateRoot = filepath.Dir(r.Root)
	}
	p.RuntimeBoot = func(_ context.Context, _ contracts.Device, hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
		return bootIdentityFromHello(hello)
	}
	return p
}

func word(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// AAMS rejects overlapping UiTestKit connections on one device. Serialize HDC
// layout dumps from editor capture and the WLAN dialog watcher independently
// for each target. An interrupted HDC command may still be exiting on device.
func (p *Provider) layoutDumpGate(d contracts.Device) chan struct{} {
	key := d.DebugTarget
	p.dumpMu.Lock()
	if p.dumpGates == nil {
		p.dumpGates = map[string]chan struct{}{}
	}
	gate, ok := p.dumpGates[key]
	if !ok {
		gate = make(chan struct{}, 1)
		p.dumpGates[key] = gate
	}
	p.dumpMu.Unlock()
	return gate
}

func (p *Provider) acquireLayoutDump(ctx context.Context, d contracts.Device) (func(), error) {
	gate := p.layoutDumpGate(d)
	select {
	case gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-gate
			return nil, err
		}
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

const extensionRunnerPreparationKey = "vilox_preparation"

func harmonyRunnerArgs(preparationID string, bootstrap []byte) []string {
	return []string{"test", "-b", "dev.vilox.mobile", "-m", "entry_test", "-s", "unittest", "OpenHarmonyTestRunner", "-s", "vilox_action", "serve", "-s", extensionRunnerPreparationKey, preparationID, "-s", "vilox_connection", base64.StdEncoding.EncodeToString(bootstrap)}
}

func (p *Provider) shell(ctx context.Context, d contracts.Device, args []string) ([]byte, error) {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	words := make([]string, len(args))
	for i, v := range args {
		words[i] = word(v)
	}
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", strings.Join(words, " ")}, Timeout: time.Minute})
}

func (p *Provider) wakeHarmonyScreen(ctx context.Context, d contracts.Device) error {
	if _, err := p.shell(ctx, d, []string{"power-shell", "wakeup"}); err != nil {
		return err
	}
	if _, err := p.shell(ctx, d, []string{"power-shell", "timeout", "-o", "3600000"}); err != nil {
		return err
	}
	return nil
}

func (p *Provider) runShellScript(ctx context.Context, d contracts.Device, body string) ([]byte, error) {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	marker := "__VILOX_SHELL_EXIT__"
	script := "/bin/sh -c " + word(body) + "; result=$?; printf '\n" + marker + "%s\n' \"$result\""
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", word("/bin/sh") + " " + word("-c") + " " + word(script)}, Timeout: time.Minute, OutputLimit: 4 << 20})
	if err != nil {
		return raw, err
	}
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	index := bytes.LastIndex(raw, []byte("\n"+marker))
	if index < 0 || !bytes.HasSuffix(raw, []byte("\n")) {
		return raw, errors.New("HARMONY_SHELL_EXIT_INVALID")
	}
	code := string(raw[index+1+len(marker) : len(raw)-1])
	if code == "" || strings.Trim(code, "0123456789") != "" {
		return raw, errors.New("HARMONY_SHELL_EXIT_INVALID")
	}
	if code == "0" {
		return raw[:index], nil
	}
	return raw[:index], fmt.Errorf("HARMONY_SHELL_EXIT_%s", code)
}

type hapManifest struct {
	App struct {
		BundleName     string `json:"bundleName"`
		VersionCode    int    `json:"versionCode"`
		MinAPIVersion  int    `json:"minAPIVersion"`
		CompileSDKType string `json:"compileSdkType"`
	} `json:"app"`
	Module struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"module"`
}

func hapMetadata(path string) (hapManifest, error) {
	var manifest hapManifest
	archive, e := zip.OpenReader(path)
	if e != nil {
		return manifest, e
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.Name != "module.json" {
			continue
		}
		r, e := file.Open()
		if e != nil {
			return manifest, e
		}
		bytes, e := io.ReadAll(io.LimitReader(r, 2<<20))
		r.Close()
		if e != nil {
			return manifest, e
		}
		if e = json.Unmarshal(bytes, &manifest); e != nil {
			return manifest, e
		}
		if manifest.App.BundleName == "" || manifest.Module.Name == "" {
			return manifest, errors.New("HAP_IDENTITY_MISSING")
		}
		return manifest, nil
	}
	return manifest, errors.New("HAP_MODULE_MANIFEST_MISSING")
}
func hapIdentity(path string) (string, error) { m, e := hapMetadata(path); return m.App.BundleName, e }

func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if prep.Artifact == "" {
		prep.Artifact = p.ExecutorArtifact
	}
	if prep.TestArtifact == "" {
		prep.TestArtifact = p.ExecutorTestArtifact
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	testArtifact, e := filepath.Abs(prep.TestArtifact)
	if e != nil || prep.TestArtifact == "" {
		return r, &providers.PrepareError{Code: "HARMONY_TEST_HAP_REQUIRED", BeforeEffect: true}
	}
	r.Parameters["testArtifact"] = testArtifact
	target := r.BaseDevice.DebugTarget
	if target == "" || strings.ContainsAny(target, " \r\n") {
		return r, errors.New("HARMONY_DEBUG_IDENTITY_INVALID")
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	if e := validateDeviceIdentity(r.BaseDevice); e != nil {
		return r, &providers.PrepareError{Code: "HARMONY_HARDWARE_IDENTITY_REQUIRED", BeforeEffect: true}
	}
	api, e := p.targetAPI(ctx, r.BaseDevice)
	if e != nil {
		return r, &providers.PrepareError{Code: "HARMONY_TARGET_API_INVALID", BeforeEffect: true, Cause: e}
	}
	backend := "public-api26"
	if api < 26 {
		backend = "extension"
		architecture, e := p.uiTestBridgeArchitecture(ctx, r.BaseDevice)
		if e != nil {
			return r, &providers.PrepareError{Code: "HARMONY_UITEST_BRIDGE_ARCHITECTURE_INVALID", BeforeEffect: true}
		}
		if _, err := uiTestBridgeArtifact(artifact, architecture); err != nil {
			return r, &providers.PrepareError{Code: "HARMONY_UITEST_BRIDGE_ARTIFACT_INVALID", BeforeEffect: true}
		}
		r.Bindings["harmonyUiTestArchitecture"] = architecture
	}
	r.Bindings["harmonyUiTestBackend"] = backend
	providers.AddStep(&r, "wake_screen")
	providers.AddStep(&r, "install")
	providers.AddStep(&r, "configure")
	providers.AddStep(&r, "editor_service", "harmony_editor_jobs", "harmony_editor_service")
	providers.AddStep(&r, "editor_forward", "harmony_editor_forward")
	if backend == "extension" {
		providers.AddStep(&r, "uitest_material", "harmony_uitest_material")
		providers.AddStep(&r, "uitest_forward", "harmony_uitest_forward")
		providers.AddStep(&r, "uitest_start", "harmony_uitest_process")
	}
	providers.AddStep(&r, "forward", "native_forward")
	providers.AddStep(&r, "launch", "native_launcher", "harmony_native_process")
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}
func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	target := r.BaseDevice.DebugTarget
	switch r.Steps[index].Kind {
	case "wake_screen":
		if err := p.wakeHarmonyScreen(ctx, r.BaseDevice); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{}, nil
	case "install":
		return p.executeHAPInstallation(ctx, r, index)
	case "editor_service":
		if err := p.startEditorService(r); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	case "editor_forward":
		if err := p.openEditorForward(ctx, r); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	case "uitest_material":
		return p.installUiTestBridge(ctx, r, index)
	case "uitest_forward":
		port := providers.BindingInt(r, "harmonyUiTestForwardPort")
		actual, err := p.PlatformProvider.ForwardHarmony(ctx, r.DeviceID, target, port, providers.HarmonyUiTestDevicePort)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Binding: map[string]any{"harmonyUiTestForwardPort": actual}, Resources: providers.FinishedResources(r, index)}, nil
	case "uitest_start":
		return p.startUiTestBridge(ctx, r, index)
	case "configure":
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 37191, providers.SystemApps(r))
		editorBinding, e := p.configureEditor(ctx, r, bootstrap)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		port, e := providers.FreePort()
		if e != nil {
			return providers.PreparationResult{}, e
		}
		binding := editorBinding
		binding["configurationPreparationId"] = r.PreparationID
		binding["forwardPort"], binding["forwardTarget"], binding["endpoint"] = port, "tcp:37191", "http://127.0.0.1:"+strconv.Itoa(port)
		if providers.BindingString(r, "harmonyUiTestBackend") == "extension" {
			capturePort, err := providers.FreePort()
			if err != nil {
				return providers.PreparationResult{}, err
			}
			binding["harmonyUiTestForwardPort"] = capturePort
		}
		return providers.PreparationResult{Binding: binding, Resources: providers.FinishedResources(r, index)}, nil
	case "forward":
		port := providers.BindingInt(r, "forwardPort")
		actual, e := p.PlatformProvider.ForwardHarmony(ctx, r.DeviceID, target, port, providers.HarmonyNativeDevicePort)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"forwardPort": actual, "endpoint": "http://127.0.0.1:" + strconv.Itoa(actual)}, Resources: providers.FinishedResources(r, index)}, nil
	case "launch":
		if e := p.terminateApp(ctx, r.BaseDevice, "dev.vilox.mobile", providers.Run); e != nil {
			return providers.PreparationResult{}, e
		}
		_, raw, e := p.LoadBootstrap(r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		args := append([]string{"aa"}, harmonyRunnerArgs(r.PreparationID, raw)...)
		words := []string{}
		for _, arg := range args {
			words = append(words, word(arg))
		}
		if e = p.startRunner(r, []string{"-t", target, "shell", strings.Join(words, " ")}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	case "native_connect":
		result, err := p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"))
		if err != nil {
			return result, err
		}
		if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
			if err := p.ProbeControl(ctx, result.Device); err != nil {
				return result, err
			}
		}
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func (p *Provider) executeHAPInstallation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	mainHAP, err := providers.FreezeNamedFile(p.Registry, r, "artifact", "hap-pair/entry")
	if err != nil {
		return providers.PreparationResult{}, err
	}
	testHAP, err := providers.FreezeNamedFile(p.Registry, r, "testArtifact", "hap-pair/entry_test")
	if err != nil {
		return providers.PreparationResult{}, err
	}
	main, mainErr := hapMetadata(mainHAP)
	test, testErr := hapMetadata(testHAP)
	const bundle = "dev.vilox.mobile"
	if mainErr != nil || testErr != nil || main.App.BundleName != bundle || test.App.BundleName != bundle ||
		main.Module.Name != "entry" || test.Module.Name != "entry_test" ||
		main.App.VersionCode < 1 || main.App.VersionCode != test.App.VersionCode {
		return providers.PreparationResult{}, &providers.PrepareError{Code: "HARMONY_EXECUTOR_HAP_PAIR_INVALID", BeforeEffect: true}
	}
	expected := main.App.VersionCode
	present, err := p.bundlePresent(ctx, r.BaseDevice, bundle)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if present {
		installed, modules, err := p.installedBundleState(ctx, r.BaseDevice, bundle)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		if installed == expected && modules["entry"] == expected && modules["entry_test"] == expected {
			return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
		}
	}
	if err := p.prepareSigning(ctx, r, mainHAP, testHAP); err != nil {
		return providers.PreparationResult{}, err
	}
	raw, err := p.installHAP(ctx, r.BaseDevice.DebugTarget, filepath.Dir(mainHAP))
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if hapInstallFailure(raw) {
		return providers.PreparationResult{}, errors.New("HARMONY_HAP_INSTALL_REJECTED " + strings.TrimSpace(string(raw)))
	}
	installed, modules, err := p.installedBundleState(ctx, r.BaseDevice, bundle)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if installed == expected && modules["entry"] == expected && modules["entry_test"] == expected {
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	}
	return providers.PreparationResult{}, fmt.Errorf("HARMONY_HAP_INSTALL_VERSION_MISMATCH bundle %d, entry %d, entry_test %d, expected %d",
		installed, modules["entry"], modules["entry_test"], expected)
}

func (p *Provider) installHAP(ctx context.Context, target, artifact string) ([]byte, error) {
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: harmonyInstallArgsFor(target, artifact, false), Timeout: 5 * time.Minute})
}

// hdc reports bm's rejection on stdout while exiting 0.
func hapInstallFailure(raw []byte) bool {
	text := strings.ToLower(string(raw))
	return strings.Contains(text, "error:") || strings.Contains(text, "failed to install") || strings.Contains(text, "code:9568")
}

func hapInstallationIdentity(path string) (int, string, error) {
	manifest, err := hapMetadata(path)
	if err != nil {
		return 0, "", err
	}
	if manifest.App.VersionCode < 1 {
		return 0, "", errors.New("HAP_VERSION_CODE_INVALID")
	}
	return manifest.App.VersionCode, manifest.Module.Name, nil
}
