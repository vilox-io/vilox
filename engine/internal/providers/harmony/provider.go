package harmony

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Provider struct{ *providers.PlatformProvider }

func New(tool string, r *providers.AgentRegistry) *Provider {
	return &Provider{&providers.PlatformProvider{Name: "harmony", Tool: tool, Registry: r}}
}
func word(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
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
		BundleName string `json:"bundleName"`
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
	if r.Kind == "wireless" || prep.CARef != "" {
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
		return r, &providers.PrepareError{Code: "HARMONY_HELPER_BUNDLE_MISMATCH", BeforeEffect: true}
	}
	testArtifact, e := filepath.Abs(prep.TestArtifact)
	if e != nil || prep.TestArtifact == "" {
		return r, &providers.PrepareError{Code: "HARMONY_TEST_HAP_REQUIRED", BeforeEffect: true}
	}
	testInfo, e := hapMetadata(testArtifact)
	if e != nil || testInfo.App.BundleName != "dev.vilox.mobile" || testInfo.Module.Name != "entry_test" || testInfo.Module.Type != "feature" {
		return r, &providers.PrepareError{Code: "HARMONY_TEST_MODULE_MISMATCH", BeforeEffect: true}
	}
	testHash, e := providers.ArtifactHash(testArtifact)
	if e != nil {
		return r, e
	}
	r.Parameters["testArtifact"] = testArtifact
	r.Parameters["testArtifactHash"] = testHash
	target := providers.DebugTarget(r.BaseDevice)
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
	r.BindingProof["harmonyUDID"] = udid
	r.BindingProof["harmonyRunnerBundle"] = "dev.vilox.mobile"
	if boot, err := p.Boot(ctx, r.BaseDevice); err == nil {
		r.BindingProof["harmonyBootIdentity"] = boot
	}
	hash, e := providers.ArtifactHash(artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["artifactHash"] = hash
	providers.AddStep(&r, "snapshot", "private_material")
	providers.AddStep(&r, "snapshot_test", "private_test_material")
	providers.AddStep(&r, "install", "harmony_main_installation")
	providers.AddStep(&r, "install_test", "harmony_test_installation")
	providers.AddStep(&r, "installation_key", "harmony_key_probe")
	providers.AddStep(&r, "credentials")
	providers.AddStep(&r, "forward", "native_forward")
	providers.AddStep(&r, "launch", "native_launcher", "harmony_native_process")
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}
func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if r.Kind == "wireless" || providers.Parameter(r, "clientBundleRef") != "" {
		d := r.BaseDevice
		step := r.Steps[index].Kind
		if r.Kind == "wireless" {
			d.DebugTarget = providers.Parameter(r, "address")
		}
		verify := func() error {
			if err := p.verifyDeviceIdentity(ctx, d); err != nil {
				return err
			}
			if r.Kind == "wireless" && r.BaseDevice.BootIdentity != "" {
				boot, err := p.Boot(ctx, d)
				if err != nil || boot != r.BaseDevice.BootIdentity {
					return errors.New("PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
				}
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
		if e == nil && result.Device.DeviceID != "" {
			boot, err := p.Boot(ctx, d)
			if r.Kind == "wireless" && r.BaseDevice.BootIdentity != "" && (err != nil || boot != r.BaseDevice.BootIdentity) {
				return result, errors.New("PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
			}
			if err == nil {
				result.Device.BootIdentity = boot
			}
		}
		return result, e
	}
	if e := p.verifyPreparationIdentity(ctx, r); e != nil {
		return providers.PreparationResult{}, e
	}
	target := providers.DebugTarget(r.BaseDevice)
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
	case "install", "install_test":
		snapshot := providers.BindingString(r, "artifactSnapshot")
		hashKey := "artifactHash"
		if r.Steps[index].Kind == "install_test" {
			snapshot = providers.BindingString(r, "testArtifactSnapshot")
			hashKey = "testArtifactHash"
		}
		if hash, e := providers.ArtifactHash(snapshot); e != nil || hash != providers.Parameter(r, hashKey) {
			return providers.PreparationResult{}, errors.New("PREPARATION_SNAPSHOT_CHANGED")
		}
		out, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "install", "-r", snapshot}, Timeout: 2 * time.Minute})
		if e != nil || !installComplete(out) {
			return providers.PreparationResult{}, errors.New("HARMONY_INSTALL_UNCONFIRMED")
		}
		if e = p.verifyPreparationIdentity(ctx, r); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "hdc-install-completed:"+r.Steps[index].StepID, false)}, nil
	case "installation_key":
		return p.prepareInstallationKey(ctx, r, index)
	case "credentials":
		public, e := base64.StdEncoding.DecodeString(providers.BindingString(r, "installationKey"))
		if e != nil {
			return providers.PreparationResult{}, e
		}
		dir := providers.PreparationDir(p.Registry, r)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return providers.PreparationResult{}, e
		}
		bootstrap, client, e := providers.GeneratePublicBootstrap(ctx, dir, r.DeviceID, "127.0.0.1", 37191, providers.AllowedApps(r), public)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if e = p.SaveBootstrap(r, bootstrap, client); e != nil {
			return providers.PreparationResult{}, e
		}
		port, e := providers.FreePort()
		if e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"controllerBinding": bootstrap.ControllerBinding, "forwardPort": port, "forwardTarget": "tcp:37191", "endpoint": "https://127.0.0.1:" + strconv.Itoa(port)}, Resources: providers.FinishedResources(r, index, "scoped-credentials:"+r.PreparationID, true)}, nil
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
		args := []string{"aa", "test", "-b", "dev.vilox.mobile", "-m", "entry_test", "-s", "unittest", "OpenHarmonyTestRunner", "-s", "vilox_action", "serve", "-s", "vilox_preparation", r.PreparationID, "-s", "vilox_public_bootstrap", base64.StdEncoding.EncodeToString(raw)}
		words := []string{}
		for _, arg := range args {
			words = append(words, word(arg))
		}
		if e = p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-t", target, "shell", strings.Join(words, " ")}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-uitest:"+r.PreparationID, true)}, nil
	case "native_connect":
		result, err := p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"), providers.Reference(r), providers.BindingString(r, "controllerBinding"))
		if err != nil {
			return result, err
		}
		boot, err := p.Boot(ctx, r.BaseDevice)
		if expected := providers.BindingString(r, "harmonyBootIdentity"); expected != "" && (err != nil || boot != expected) {
			return result, errors.New("HARMONY_PREPARATION_BOOT_CHANGED_OR_UNCONFIRMED")
		}
		if err == nil {
			result.Device.BootIdentity = boot
		}
		status, basis := "unsupported", "platform does not expose a trusted kernel boot nonce"
		if err == nil {
			status, basis = "available", "canonical hardware kernel boot nonce read; changed-boot recovery still requires old producer closure"
		}
		result.Device.Capabilities["boot.identity"] = contracts.Capability{Operation: "boot.identity", Status: status, Basis: basis, CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion}
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func (p *Provider) ClosePreparationResourceVia(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind != "harmony_key_probe" && resource.Kind != "harmony_native_process" {
		return "", errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
	}
	if err := providers.ValidatePreparationCarrier(r, carrier); err != nil {
		return "", err
	}
	return p.closeOwnedNativeProcessOn(ctx, r, carrier, true)
}

func (p *Provider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind == "private_test_material" {
		path := filepath.Join(providers.PreparationDir(p.Registry, r), "test-artifact.hap")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return "private-test-artifact-removed:" + r.PreparationID, nil
	}
	if resource.Kind == "harmony_key_probe" || resource.Kind == "harmony_native_process" {
		return p.closeOwnedNativeProcess(ctx, r)
	}
	if resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation" {
		// HDC process closure and current package presence do not settle an
		// already-dispatched PackageManager installation. Preserve its unknown
		// effect until an exact original platform completion can be established.
		return "", errors.New("HARMONY_INSTALL_EFFECT_COMPLETION_REQUIRED")
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
}
