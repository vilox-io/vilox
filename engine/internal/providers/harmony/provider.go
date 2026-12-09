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
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "harmony", Tool: tool, Registry: r}, emulatorTool: "/Applications/DevEco-Studio.app/Contents/tools/emulator/Emulator", processTool: "/bin/ps", socketTool: "/usr/sbin/lsof", proxyPorts: map[string]int{}}
	p.RuntimeBoot = func(_ context.Context, _ contracts.Device, hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
		return bootIdentityFromHello(hello)
	}
	return p
}

func word(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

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
	providers.AddStep(&r, "sign")
	providers.AddStep(&r, "install")
	providers.AddStep(&r, "install_test")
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
	case "install", "install_test":
		return p.executeHAPInstallation(ctx, r, index, r.Steps[index].Kind == "install_test")
	case "sign":
		// The payload ships unsigned HAPs: the operator's own debug material
		// signs frozen preparation copies on this machine, never the payload
		// itself. Signing both HAPs here, before either installation step,
		// means a signing-material failure cannot leave a half-installed pair.
		// Already-signed inputs (explicit operator artifacts) pass through
		// exactly as supplied.
		mainFrozen, err := providers.FreezeNamedFile(p.Registry, r, "artifact", "artifact")
		if err != nil {
			return providers.PreparationResult{}, err
		}
		testFrozen, err := providers.FreezeNamedFile(p.Registry, r, "testArtifact", "testArtifact")
		if err != nil {
			return providers.PreparationResult{}, err
		}
		if err = p.prepareSigning(ctx, r, mainFrozen, testFrozen); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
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

func (p *Provider) executeHAPInstallation(ctx context.Context, r contracts.PreparationRecord, index int, test bool) (providers.PreparationResult, error) {
	key := "artifact"
	if test {
		key = "testArtifact"
	}
	artifact := providers.Parameter(r, key)
	expected, module, err := hapInstallationIdentity(artifact)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	// Executor package versions are monotonic at build time because OpenHarmony
	// rejects lower versionCodes as incompatible. A matching version means this
	// payload's package is already installed; finer executor identity is verified
	// from the native source hash after the runner starts. bm dump fails when the
	// bundle is absent, which is ordinary first-preparation state, not an error.
	if installed, modules, err := p.installedHAPState(ctx, r); err == nil && installed == expected && modules[module] {
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	}
	// The sign step already froze and signed both HAPs into this preparation's
	// directory; installation consumes exactly those immutable copies.
	frozen := filepath.Join(providers.PreparationDir(p.Registry, r), key+filepath.Ext(artifact))
	raw, err := p.installHAP(ctx, r.BaseDevice.DebugTarget, frozen)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if hapInstallFailure(raw) {
		return providers.PreparationResult{}, errors.New("HARMONY_HAP_INSTALL_REJECTED " + strings.TrimSpace(string(raw)))
	}
	installed, modules, err := p.installedHAPState(ctx, r)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if installed != expected {
		return providers.PreparationResult{}, fmt.Errorf("HARMONY_HAP_INSTALL_VERSION_MISMATCH installed version %d, expected version %d", installed, expected)
	}
	if !modules[module] {
		return providers.PreparationResult{}, fmt.Errorf("HARMONY_HAP_INSTALL_MODULE_MISSING module %s", module)
	}
	return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
}

func (p *Provider) installHAP(ctx context.Context, target, artifact string) ([]byte, error) {
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: harmonyInstallArgsFor(target, artifact, false), Timeout: 5 * time.Minute})
}

func (p *Provider) installedHAPState(ctx context.Context, r contracts.PreparationRecord) (int, map[string]bool, error) {
	raw, err := p.shell(ctx, r.BaseDevice, []string{"bm", "dump", "-n", "dev.vilox.mobile"})
	if err != nil {
		return 0, nil, err
	}
	return appInspectionInstalled(raw, "dev.vilox.mobile")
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
