package harmony

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Provider struct {
	CertificateCAHash func(context.Context) (string, error)
	*providers.PlatformProvider
	emulatorTool   string
	processTool    string
	socketTool     string
	editorMu       sync.Mutex
	editorServices map[string]*editorCaptureService
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "harmony", Tool: tool, Registry: r}, emulatorTool: "/Applications/DevEco-Studio.app/Contents/tools/emulator/Emulator", processTool: "/bin/ps", socketTool: "/usr/sbin/lsof"}
	p.RuntimeBoot = func(_ context.Context, _ contracts.Device, hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
		return bootIdentityFromHello(hello)
	}
	return p
}

// Keep the original control cause in the protected Engine log before authority
// reports DEVICE_CONTROL_UNAVAILABLE. This does not reattach or retry a hello.
func (p *Provider) ProbeControl(ctx context.Context, d contracts.Device) error {
	err := p.PlatformProvider.ProbeControl(ctx, d)
	if err == nil {
		return nil
	}
	attributes := []any{"deviceId", d.DeviceID, "preparationId", d.PreparationID,
		"sessionId", d.SessionID, "connectionGeneration", d.ConnectionGeneration,
		"causes", providers.FailureCauses(err)}
	var transport *providers.TransportError
	if errors.As(err, &transport) {
		attributes = append(attributes, "transportWritten", transport.Written)
	}
	if cause := ctx.Err(); cause != nil {
		attributes = append(attributes, "contextError", cause.Error())
	}
	slog.WarnContext(ctx, "Harmony native control probe failed", attributes...)
	return err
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

type hapManifest struct {
	App struct {
		BundleName     string `json:"bundleName"`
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

// The public-api26 runner validates bootstrap identity before backend selection.
// Check the selected runner as well as the bridge preflight for older APIs.
func validateRunnerArtifact(path, sourceHash string) error {
	invalid := func(cause error) error {
		return &providers.PrepareError{Code: "HARMONY_RUNNER_ARTIFACT_INVALID", BeforeEffect: true, Cause: cause}
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return invalid(err)
	}
	defer archive.Close()
	var runner *zip.File
	for _, file := range archive.File {
		if file.Name == "ets/modules.abc" {
			if runner != nil {
				return invalid(nil)
			}
			runner = file
		}
	}
	if runner == nil || runner.UncompressedSize64 == 0 || runner.UncompressedSize64 > 32<<20 {
		return invalid(nil)
	}
	reader, err := runner.Open()
	if err != nil {
		return invalid(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, (32<<20)+1))
	if err != nil {
		return invalid(err)
	}
	if len(data) > 32<<20 {
		return invalid(nil)
	}
	if !bytes.Contains(data, []byte(sourceHash)) || !bytes.Contains(data, []byte(contracts.NativeSchemaHash)) {
		return &providers.PrepareError{Code: "HARMONY_RUNNER_SOURCE_MISMATCH", BeforeEffect: true}
	}
	return nil
}

func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if r.Kind == "wireless" {
		if e := p.verifyDeviceIdentity(ctx, r.BaseDevice); e != nil {
			return r, &providers.PrepareError{Code: "HARMONY_HARDWARE_IDENTITY_UNCONFIRMED", BeforeEffect: true}
		}
		return p.PlatformProvider.PlanPreparation(ctx, r, prep)
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	mainInfo, e := hapMetadata(artifact)
	if e != nil || mainInfo.App.BundleName != "dev.vilox.mobile" || mainInfo.Module.Name != "entry" || mainInfo.Module.Type != "entry" {
		return r, &providers.PrepareError{Code: "HARMONY_EXECUTOR_BUNDLE_MISMATCH", BeforeEffect: true}
	}
	testArtifact, e := filepath.Abs(prep.TestArtifact)
	if e != nil || prep.TestArtifact == "" {
		return r, &providers.PrepareError{Code: "HARMONY_TEST_HAP_REQUIRED", BeforeEffect: true}
	}
	testInfo, e := hapMetadata(testArtifact)
	if e != nil || testInfo.App.BundleName != "dev.vilox.mobile" || testInfo.Module.Name != "entry_test" || testInfo.Module.Type != "feature" {
		return r, &providers.PrepareError{Code: "HARMONY_TEST_MODULE_MISMATCH", BeforeEffect: true}
	}
	sourceHash := contracts.NativeSourceHashes["harmony"]
	if identity := providers.Parameter(r, "captureSourceControllerHash"); identity != "" && identity != sourceHash {
		return r, errors.New("HARMONY_CAPTURE_CONTROLLER_SOURCE_MISMATCH")
	}
	if err := validateRunnerArtifact(testArtifact, sourceHash); err != nil {
		return r, err
	}
	testHash, e := providers.ArtifactHash(testArtifact)
	if e != nil {
		return r, e
	}
	r.Parameters["testArtifact"] = testArtifact
	r.Parameters["testArtifactHash"] = testHash
	target := r.BaseDevice.DebugTarget
	if target == r.BaseDevice.PlatformIdentityRef || strings.ContainsAny(target, " \r\n") {
		return r, errors.New("HARMONY_DEBUG_IDENTITY_INVALID")
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	udid, e := p.hardwareIdentity(ctx, r.BaseDevice)
	if e != nil || r.BaseDevice.PlatformIdentityRef != "harmony:"+udid {
		return r, &providers.PrepareError{Code: "HARMONY_HARDWARE_IDENTITY_UNCONFIRMED", BeforeEffect: true}
	}
	api, e := p.targetAPI(ctx, r.BaseDevice)
	if e != nil {
		return r, &providers.PrepareError{Code: "HARMONY_TARGET_API_UNCONFIRMED", BeforeEffect: true, Cause: e}
	}
	backend := "public-api26"
	if api < 26 {
		backend = "extension"
		architecture, e := p.uiTestBridgeArchitecture(ctx, r.BaseDevice)
		if e != nil {
			return r, &providers.PrepareError{Code: "HARMONY_UITEST_BRIDGE_ARCHITECTURE_UNCONFIRMED", BeforeEffect: true}
		}
		bridge, err := uiTestBridgeArtifact(artifact, architecture)
		if err != nil {
			return r, &providers.PrepareError{Code: "HARMONY_UITEST_BRIDGE_ARTIFACT_INVALID", BeforeEffect: true}
		}
		r.BindingProof["harmonyUiTestArchitecture"] = architecture
		r.BindingProof["harmonyUiTestSourceHash"] = contracts.NativeSourceHashes["harmony"]
		r.BindingProof["harmonyUiTestArtifactHash"] = fmt.Sprintf("%x", sha256.Sum256(bridge))
	}
	r.BindingProof["harmonyUiTestBackend"] = backend
	r.BindingProof["harmonyAPI"] = api
	r.BindingProof["harmonyUDID"] = udid
	r.BindingProof["harmonyRunnerBundle"] = "dev.vilox.mobile"
	// Both installation products must be compatible before any setup effect.
	// A test HAP can have a higher minimum API than its main HAP.
	for _, product := range []string{artifact, testArtifact} {
		if err := p.ValidateInstallArtifact(ctx, r.BaseDevice, "dev.vilox.mobile", product); err != nil {
			return r, err
		}
	}
	hash, e := providers.ArtifactHash(artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["artifactHash"] = hash
	// Stable role paths bind both products even when the source HAPs live in
	// different output directories. Recovery checks this exact frozen pair.
	mainStat, statErr := os.Lstat(artifact)
	testStat, testStatErr := os.Lstat(testArtifact)
	if statErr != nil || testStatErr != nil || !mainStat.Mode().IsRegular() || !testStat.Mode().IsRegular() || os.SameFile(mainStat, testStat) {
		return r, errors.New("HARMONY_REGULAR_MAIN_AND_TEST_HAP_REQUIRED")
	}
	r.Parameters["productEntries"] = []providers.ProductEntry{{Path: "artifact.hap", Hash: hash, Mode: uint32(mainStat.Mode().Perm() & 0700)}, {Path: "test-artifact.hap", Hash: testHash, Mode: uint32(testStat.Mode().Perm() & 0700)}}
	providers.AddStep(&r, "snapshot", "private_material")
	providers.AddStep(&r, "snapshot_test", "private_test_material")
	r.Parameters["artifactSize"] = strconv.FormatInt(mainStat.Size(), 10)
	r.Parameters["testArtifactSize"] = strconv.FormatInt(testStat.Size(), 10)
	providers.AddStep(&r, "install_source", "harmony_main_install_source")
	providers.AddStep(&r, "install", "harmony_main_installation")
	providers.AddStep(&r, "install_test_source", "harmony_test_install_source")
	providers.AddStep(&r, "install_test", "harmony_test_installation")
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
	if r.Kind == "wireless" {
		d := r.BaseDevice
		step := r.Steps[index].Kind
		if r.Kind == "wireless" {
			d.DebugTarget = providers.Parameter(r, "address")
		}
		verify := func() error {
			if err := p.verifyDeviceIdentity(ctx, d); err != nil {
				return err
			}
			return nil
		}
		if step != "wireless_connect" && step != "wireless_port" {
			if e := verify(); e != nil {
				return providers.PreparationResult{}, e
			}
		}
		result, e := p.PlatformProvider.ExecutePreparation(ctx, r, index)
		if e == nil && step != "wireless_port" {
			e = verify()
		}
		return result, e
	}
	if e := p.verifyPreparationIdentity(ctx, r); e != nil {
		return providers.PreparationResult{}, e
	}
	target := r.BaseDevice.DebugTarget
	switch r.Steps[index].Kind {
	case "snapshot":
		snapshot, e := providers.FreezeFile(p.Registry, r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"artifactSnapshot": snapshot}, Resources: providers.FinishedResources(r, index, "frozen-hap:"+r.PreparationID, true)}, nil
	case "snapshot_test":
		snapshot, e := providers.FreezeNamedFile(p.Registry, r, "testArtifact", "testArtifactHash", "test-artifact")
		if e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"testArtifactSnapshot": snapshot}, Resources: providers.FinishedResources(r, index, "frozen-test-hap:"+r.PreparationID, true)}, nil
	case "install_source", "install_test_source":
		return p.prepareInstallationStep(ctx, r, index, r.Steps[index].Kind == "install_test_source")
	case "install", "install_test":
		return p.executeInstallationStep(ctx, r, index, r.Steps[index].Kind == "install_test")
	case "editor_service":
		if err := p.startEditorService(r); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-editor-service:"+r.PreparationID, true)}, nil
	case "editor_forward":
		route, err := p.editorRoute(r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		proof, err := p.OpenHostRoute(ctx, route)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, proof, true)}, nil
	case "uitest_material":
		return p.installUiTestBridge(ctx, r, index)
	case "uitest_forward":
		port := providers.BindingInt(r, "harmonyUiTestForwardPort")
		if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "tcp:" + strconv.Itoa(port), "tcp:37192"}}); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-layout-forward:"+r.PreparationID, true)}, nil
	case "uitest_start":
		return p.startUiTestBridge(ctx, r, index)
	case "configure":
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 37191, providers.AllowedApps(r))
		if p.CertificateCAHash == nil {
			return providers.PreparationResult{}, errors.New("HARMONY_CERTIFICATE_CA_SOURCE_REQUIRED")
		}
		caHash, e := p.CertificateCAHash(ctx)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		decoded, e := hex.DecodeString(caHash)
		if e != nil || len(decoded) != sha256.Size || strings.ToLower(caHash) != caHash {
			return providers.PreparationResult{}, errors.New("HARMONY_CERTIFICATE_CA_HASH_INVALID")
		}
		bootstrap.HarmonyCASHA256 = &caHash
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
		return providers.PreparationResult{Binding: binding, Resources: providers.FinishedResources(r, index, "connection-settings:"+r.PreparationID, true)}, nil
	case "forward":
		port := providers.BindingInt(r, "forwardPort")
		if _, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "tcp:" + strconv.Itoa(port), "tcp:37191"}}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-hdc-forward:"+strconv.Itoa(port), true)}, nil
	case "launch":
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
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-uitest:"+r.PreparationID, true)}, nil
	case "native_connect":
		result, err := p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"))
		if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
			source, sourceErr := p.publicUiTestSource(ctx, r)
			if sourceErr != nil {
				return result, errors.Join(err, sourceErr)
			}
			if result.Binding == nil {
				result.Binding = map[string]any{}
			}
			// Source identity remains a closure fact even if control qualification
			// fails. The failed preparation still cannot publish a ready device.
			result.Binding["harmonyPublicSession"] = source
			if err != nil {
				return result, err
			}
			if err := p.ProbeControl(ctx, result.Device); err != nil {
				return result, err
			}
		}
		if err != nil {
			return result, err
		}
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func (p *Provider) ClosePreparationResourceVia(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind != "harmony_native_process" && resource.Kind != "harmony_uitest_process" && resource.Kind != "harmony_uitest_material" && resource.Kind != "harmony_editor_jobs" && resource.Kind != "harmony_main_installation" && resource.Kind != "harmony_test_installation" && resource.Kind != "harmony_main_install_source" && resource.Kind != "harmony_test_install_source" {
		return "", errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
	}
	if resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_main_install_source" || resource.Kind == "harmony_test_install_source" {
		if retirement, ok := providers.ExecutorResourceRetirement(ctx); ok {
			return p.closePreparationInstallationAfterExecutorRetirement(ctx, r, resource, carrier, retirement)
		}
		return p.closePreparationInstallationOn(ctx, r, resource, carrier)
	}
	if resource.Kind == "harmony_editor_jobs" {
		return p.closeEditorJobs(ctx, r, carrier)
	}
	if strings.HasPrefix(resource.Kind, "harmony_uitest_") {
		// UiTest resources are created before native_connect and therefore may
		// have neither CandidateDevice nor a boot/session identity. Their exact
		// process, source and forward receipts provide source ownership; this
		// carrier proves the same current hardware.
		if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
			return "", err
		}
	} else if r.CandidateDevice.DeviceID != "" {
		if err := providers.ValidatePreparationCarrier(r, carrier); err != nil {
			return "", err
		}
	} else if carrier.BootIdentity == "" || carrier.BootIdentity != r.BaseDevice.BootIdentity {
		return "", errors.New("PREPARATION_CARRIER_IDENTITY_REQUIRED")
	}
	if resource.Kind != "harmony_native_process" {
		return p.closeUiTestBridgeResourceOn(ctx, r, resource, carrier)
	}
	return p.closeOwnedNativeProcessOn(ctx, r, carrier)
}

func (p *Provider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind == "private_material" {
		if retirement, ok := providers.ExecutorResourceRetirement(ctx); ok {
			path := providers.PreparationDir(p.Registry, r)
			if err := os.RemoveAll(path); err != nil {
				return "", err
			}
			return "private-material-cleared-after-executor-retirement:" + retirement.Proof, nil
		}
		if err := requireRunnerDiagnosticCheckpoint(r, resource); err != nil {
			return "", err
		}
	}
	if resource.Kind == "harmony_editor_service" {
		return p.closeEditorService(ctx, r)
	}
	if resource.Kind == "harmony_editor_jobs" {
		return p.closeEditorJobs(ctx, r, r.BaseDevice)
	}
	if resource.Kind == "harmony_editor_forward" {
		route, err := p.editorRoute(r)
		if err != nil {
			return "", err
		}
		return p.CloseHostRoute(ctx, route)
	}
	if strings.HasPrefix(resource.Kind, "harmony_uitest_") {
		return p.closeUiTestBridgeResource(ctx, r, resource)
	}
	if resource.Kind == "private_test_material" {
		path := filepath.Join(providers.PreparationDir(p.Registry, r), "test-artifact.hap")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return "private-test-artifact-removed:" + r.PreparationID, nil
	}
	if resource.Kind == "harmony_native_process" {
		return p.closeOwnedNativeProcess(ctx, r)
	}
	if resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_main_install_source" || resource.Kind == "harmony_test_install_source" {
		return p.closePreparationInstallation(ctx, r, resource)
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
}
