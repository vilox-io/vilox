package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Provider struct{ *providers.PlatformProvider }

func New(tool string, r *providers.AgentRegistry) *Provider {
	return &Provider{&providers.PlatformProvider{Name: "android", Tool: tool, Registry: r}}
}
func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if r.Kind == "wireless" {
		if e := p.verifyDeviceIdentity(ctx, r.BaseDevice); e != nil {
			return r, &providers.PrepareError{Code: "ANDROID_HARDWARE_IDENTITY_UNCONFIRMED", BeforeEffect: true}
		}
		return p.PlatformProvider.PlanPreparation(ctx, r, prep)
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	info, e := os.Stat(artifact)
	if e != nil || !info.Mode().IsRegular() || !strings.HasSuffix(artifact, ".apk") {
		return r, &providers.PrepareError{Code: "ANDROID_HELPER_APK_REQUIRED", BeforeEffect: true}
	}
	serial := providers.DebugTarget(r.BaseDevice)
	if serial == r.BaseDevice.PlatformIdentityRef || strings.ContainsAny(serial, " \r\n") {
		return r, errors.New("ANDROID_DEBUG_IDENTITY_INVALID")
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	if !packageID.MatchString(providers.Parameter(r, "app")) {
		return r, errors.New("ANDROID_APP_ID_REQUIRED")
	}
	aapt, e := androidTool("aapt2")
	if e != nil {
		return r, e
	}
	badging, e := providers.Run(ctx, providers.Command{Tool: aapt, Args: []string{"dump", "badging", artifact}})
	if e != nil || !strings.Contains(string(badging), "package: name='dev.vilox.mobile'") {
		return r, errors.New("ANDROID_HELPER_PACKAGE_MISMATCH")
	}
	signer, e := verifiedAPKSigner(ctx, artifact)
	if e != nil {
		return r, e
	}
	if e = p.verifyDeviceIdentity(ctx, r.BaseDevice); e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_HARDWARE_IDENTITY_UNCONFIRMED", BeforeEffect: true}
	}
	boot, e := p.Boot(ctx, r.BaseDevice)
	if e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_BOOT_IDENTITY_UNCONFIRMED", BeforeEffect: true}
	}
	user, e := p.currentUser(ctx, r.BaseDevice)
	if e != nil {
		return r, e
	}
	state, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "get-state"}})
	if e != nil || strings.TrimSpace(string(state)) != "device" {
		return r, errors.New("ANDROID_DEBUG_TRUST_REQUIRED")
	}
	hash, e := providers.ArtifactHash(artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["artifactHash"] = hash
	r.Parameters["artifactSignerSha256"] = signer
	r.BindingProof["androidSerial"] = strings.TrimPrefix(r.BaseDevice.PlatformIdentityRef, "android:")
	r.BindingProof["androidBootIdentity"] = boot
	r.BindingProof["androidUserId"] = user
	providers.AddStep(&r, "configure", "private_material")
	providers.AddStep(&r, "install_create", "package_install_session")
	providers.AddStep(&r, "install_write")
	providers.AddStep(&r, "install_commit")
	providers.AddStep(&r, "bootstrap")
	providers.AddStep(&r, "forward", "native_forward")
	providers.AddStep(&r, "launch", "native_launcher", "android_native_process")
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}
func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if r.Kind == "wireless" {
		return p.executeCarrierPreparation(ctx, r, index)
	}
	if e := p.verifyPreparationIdentity(ctx, r); e != nil {
		return providers.PreparationResult{}, e
	}
	result, e := p.executeNativePreparation(ctx, r, index)
	if e == nil {
		e = p.verifyPreparationIdentity(ctx, r)
	}
	return result, e
}
func (p *Provider) executeNativePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	serial := providers.DebugTarget(r.BaseDevice)
	var e error
	switch r.Steps[index].Kind {
	case "configure":
		snapshot, e := providers.FreezeFile(p.Registry, r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		dir := providers.PreparationDir(p.Registry, r)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return providers.PreparationResult{}, e
		}
		bootstrap := providers.NewBootstrap(r.DeviceID, "127.0.0.1", 37191, providers.AllowedApps(r))
		if e = p.SaveBootstrap(r, bootstrap); e != nil {
			return providers.PreparationResult{}, e
		}
		port, e := providers.FreePort()
		if e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"artifactSnapshot": snapshot, "controllerBinding": bootstrap.ControllerBinding, "forwardPort": port, "forwardTarget": "tcp:37191", "endpoint": "http://127.0.0.1:" + strconv.Itoa(port)}, Resources: providers.FinishedResources(r, index, "connection-settings:"+r.PreparationID, true)}, nil
	case "install_create", "install_write", "install_commit":
		return p.preparationInstall(ctx, r, index)
	case "bootstrap":
		_, raw, e := p.LoadBootstrap(r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if _, e = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "shell", "content", "write", "--uri", "content://dev.vilox.mobile.bootstrap/config"}, Stdin: raw}); e != nil {
			return providers.PreparationResult{}, e
		}
		expected := sha(raw)
		committed := false
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			reply, queryErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "shell", "content", "query", "--uri", "content://dev.vilox.mobile.bootstrap/commit"}, Timeout: 2 * time.Second})
			if queryErr == nil && strings.Contains(string(reply), expected) {
				committed = true
				break
			}
			select {
			case <-ctx.Done():
				return providers.PreparationResult{}, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		if !committed {
			return providers.PreparationResult{}, errors.New("ANDROID_BOOTSTRAP_COMMIT_UNCONFIRMED")
		}
		return providers.PreparationResult{Binding: map[string]any{"bootstrapHash": expected}}, nil
	case "forward":
		port := providers.BindingInt(r, "forwardPort")
		if _, e = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "forward", "--no-rebind", "tcp:" + strconv.Itoa(port), "tcp:37191"}}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-adb-forward:"+strconv.Itoa(port), true)}, nil
	case "launch":
		if e = p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-s", serial, "shell", "am", "instrument", "--user", providers.BindingString(r, "androidUserId"), "-w", "dev.vilox.mobile/.ViloxInstrumentation"}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-instrumentation:"+r.PreparationID, true)}, nil
	case "native_connect":
		result, e := p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"), providers.BindingString(r, "controllerBinding"))
		if e != nil {
			// Read only the exact signed App's safe diagnostic phases, never its private bootstrap.
			raw, queryErr := p.shell(ctx, r.BaseDevice, []string{"content", "query", "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
			if queryErr == nil && strings.Contains(string(raw), contracts.NativeSourceHashes["android"]) {
				result.Binding = map[string]any{"nativeDiagnostic": string(raw)}
			}
			return result, e
		}
		if boot, err := p.Boot(ctx, result.Device); err == nil {
			result.Device.BootIdentity = boot
			result.Device.Capabilities["boot.identity"] = contracts.Capability{Operation: "boot.identity", Status: "available", Basis: "canonical hardware kernel boot nonce read; recovery separately requires a changed nonce and closure of old producers", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion}
		} else {
			result.Device.Capabilities["boot.identity"] = contracts.Capability{Operation: "boot.identity", Status: "unsupported", Basis: "platform kernel boot nonce unavailable", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion}
		}
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}
func androidTool(name string) (string, error) {
	roots := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")}
	home, e := os.UserHomeDir()
	if e == nil {
		roots = append(roots, filepath.Join(home, "Android", "sdk"), filepath.Join(home, "Library", "Android", "sdk"))
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		entries, e := os.ReadDir(filepath.Join(root, "build-tools"))
		if e != nil {
			continue
		}
		for i := len(entries) - 1; i >= 0; i-- {
			p := filepath.Join(root, "build-tools", entries[i].Name(), name)
			if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("official Android SDK build tool unavailable")
}

func (p *Provider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Kind == "package_install_session" {
		return p.closeInstallSession(ctx, r)
	}
	if resource.Kind == "android_native_process" {
		proof, changed, err := providers.VerifyProcessClosedAfterBoot(ctx, providers.BindingString(r, "androidBootIdentity"),
			func(ctx context.Context) (string, error) { return p.Boot(ctx, r.BaseDevice) },
			func(ctx context.Context) ([]byte, error) {
				return p.shell(ctx, r.BaseDevice, []string{"ps", "-A", "-o", "PID,NAME"})
			})
		if changed || err != nil {
			return proof, err
		}
		return p.closeOwnedNativeProcess(ctx, r, r.BaseDevice)
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
}

func (p *Provider) executeCarrierPreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	d := r.BaseDevice
	step := r.Steps[index].Kind
	if r.Kind == "wireless" {
		d.DebugTarget = providers.Parameter(r, "address")
	}
	verify := func() error {
		if err := p.verifyDeviceIdentity(ctx, d); err != nil {
			return err
		}
		if r.Kind == "wireless" {
			boot, err := p.Boot(ctx, d)
			if err != nil || r.BaseDevice.BootIdentity == "" || boot != r.BaseDevice.BootIdentity {
				return errors.New("PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
			}
		}
		return nil
	}
	if step != "wireless_pair" && step != "wireless_port" && step != "wireless_connect" {
		if err := verify(); err != nil {
			return providers.PreparationResult{}, err
		}
	}
	result, err := p.PlatformProvider.ExecutePreparation(ctx, r, index)
	if err != nil || step == "wireless_pair" || step == "wireless_port" {
		return result, err
	}
	if err = verify(); err != nil {
		return result, err
	}
	if result.Device.DeviceID != "" {
		boot, err := p.Boot(ctx, d)
		if err != nil {
			return result, err
		}
		if r.Kind == "wireless" && boot != r.BaseDevice.BootIdentity {
			return result, errors.New("PREPARATION_CARRIER_BOOT_CHANGED_OR_UNCONFIRMED")
		}
		result.Device.BootIdentity = boot
	}
	return result, nil
}
