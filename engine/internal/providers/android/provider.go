package android

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type Provider struct {
	*providers.PlatformProvider
	ime imeSessions
}

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "android", Tool: tool, Registry: r}}
	p.DialAgent = p.openNativeAgent
	p.RuntimeBoot = func(ctx context.Context, device contracts.Device, _ contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
		value, err := p.Boot(ctx, device)
		return providers.RuntimeBootIdentity{Value: value, Source: "android kernel /proc/sys/kernel/random/boot_id over verified ADB carrier"}, err
	}
	return p
}

func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if r.Kind == "wireless" {
		if _, _, err := frozenWirelessIdentity(r); err != nil {
			return r, err
		}
		return p.PlatformProvider.PlanPreparation(ctx, r, prep)
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	info, e := os.Stat(artifact)
	if e != nil || !info.Mode().IsRegular() || !strings.HasSuffix(artifact, ".apk") {
		return r, &providers.PrepareError{Code: "ANDROID_EXECUTOR_APK_REQUIRED", BeforeEffect: true}
	}
	transport, e := p.pinTransport(ctx, r.BaseDevice, "")
	if e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_PREPARATION_TRANSPORT_UNCONFIRMED", BeforeEffect: true, Cause: e}
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	r.BindingProof["androidTransportId"] = transport.id
	r.BindingProof["debugTarget"] = transport.target
	if !packageID.MatchString(providers.Parameter(r, "app")) {
		return r, errors.New("ANDROID_APP_ID_REQUIRED")
	}
	signer, e := verifiedMobileAPKSigner(ctx, artifact)
	if e != nil {
		return r, e
	}
	user, e := p.currentUser(ctx, transport)
	if e != nil {
		return r, e
	}
	hash, e := providers.ArtifactHash(artifact)
	if e != nil {
		return r, e
	}
	r.Parameters["artifactHash"] = hash
	r.Parameters["artifactSignerSha256"] = signer
	r.BindingProof["androidUserId"] = user
	boot, e := transportBoot(ctx, transport)
	if e != nil {
		return r, e
	}
	r.BindingProof["androidNativeBootIdentity"] = boot
	installedHash, e := installedMobileHash(ctx, transport, user)
	if e != nil {
		return r, e
	}
	providers.AddStep(&r, "configure", "private_material")
	providers.AddStep(&r, "hide_error_dialogs")
	if installedHash == hash {
		providers.AddStep(&r, "verify_installation")
	} else {
		providers.AddStep(&r, "install")
	}
	providers.AddStep(&r, "app_command", "android_app_command")
	providers.AddStep(&r, "bootstrap")
	providers.AddStep(&r, "launch", "android_native_process", "native_launcher")
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}

func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	if r.Kind == "wireless" {
		return p.executeCarrierPreparation(ctx, r, index)
	}
	transport, e := p.verifiedPreparationTransport(ctx, r)
	if e != nil {
		return providers.PreparationResult{}, e
	}
	return p.executeNativePreparation(ctx, r, index, transport)
}

func (p *Provider) executeNativePreparation(ctx context.Context, r contracts.PreparationRecord, index int, transport *lifecycleTransport) (providers.PreparationResult, error) {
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
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 0, providers.AllowedApps(r))
		bootstrap.CommandScript, e = appCommandPath(r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if e = p.SaveBootstrap(r, bootstrap); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"artifactSnapshot": snapshot}, Resources: providers.FinishedResources(r, index, "connection-settings:"+r.PreparationID, true)}, nil
	case "hide_error_dialogs":
		if e = p.hideAndroidErrorDialogs(ctx, transport); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{}, nil
	case "install":
		return p.preparationInstall(ctx, r, index, transport)
	case "verify_installation":
		if err := verifyMobileArtifact(ctx, r, transport); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Binding: map[string]any{"installedArtifactHash": providers.Parameter(r, "artifactHash")}}, nil
	case "app_command":
		return p.prepareAppCommand(ctx, r, index, transport)
	case "bootstrap":
		config, raw, err := p.LoadBootstrap(r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		user := providers.BindingString(r, "androidUserId")
		if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "shell", "content", "write", "--user", user, "--uri", "content://dev.vilox.mobile.bootstrap/config"}, Stdin: raw}); err != nil {
			return providers.PreparationResult{}, err
		}
		if err = p.verifyConfiguration(ctx, transport, user, config); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Binding: map[string]any{"configurationPreparationId": r.PreparationID}}, nil
	case "launch":
		if e = p.startNativeProducer(ctx, r, transport); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-instrumentation:"+r.PreparationID, true)}, nil
	case "native_connect":
		process, e := p.waitNativeEndpoint(ctx, r, transport)
		if e != nil {
			proof := "native-listener-transport-not-opened:" + r.PreparationID
			return providers.PreparationResult{Resources: providers.FinishedResources(r, index, proof, false)},
				&providers.PrepareError{Code: e.Error(), BeforeEffect: true, Proof: proof, Cause: e}
		}
		result, e := p.nativeProviderOnTransport(transport).ConnectPrepared(ctx, r, index, process.Endpoint)
		if e != nil {
			return result, e
		}
		if err := p.verifyNativeProcess(ctx, r, transport, process); err != nil {
			return result, err
		}
		if result.Device.BootIdentity != process.BootIdentity || result.Device.SessionID == "" {
			return result, errors.New("ANDROID_NATIVE_PROCESS_BINDING_CHANGED")
		}
		process.SessionID = result.Device.SessionID
		result.Binding["androidNativeProcess"] = process
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func (p *Provider) hideAndroidErrorDialogs(ctx context.Context, transport *lifecycleTransport) error {
	if _, err := transport.shell(ctx, []string{"settings", "put", "global", "hide_error_dialogs", "1"}); err != nil {
		return &providers.PrepareError{Code: "ANDROID_HIDE_ERROR_DIALOGS_UNCONFIRMED", Cause: err}
	}
	return nil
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
	var proof string
	var err error
	if resource.Kind == "android_app_command" {
		proof, err = p.closeAppCommand(ctx, r)
	} else if resource.Kind == "android_native_process" {
		proof, err = p.closeOwnedNativeProcess(ctx, r, r.BaseDevice)
	} else {
		proof, err = p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
	}
	if err == nil && (resource.Kind == "android_native_process" || resource.Kind == "native_launcher") {
		err = p.endSessionIME(ctx, preparationDevice(r))
	}
	return proof, err
}

func (p *Provider) executeCarrierPreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	step := r.Steps[index].Kind
	switch step {
	case "wireless_connect":
		result, err := p.PlatformProvider.ExecutePreparation(ctx, r, index)
		if err != nil {
			return result, err
		}
		carrier := r.BaseDevice
		carrier.DebugTarget = providers.Parameter(r, "address")
		_, boot, err := frozenWirelessIdentity(r)
		if err != nil {
			return result, err
		}
		transport, err := p.pinTransport(ctx, carrier, boot)
		if err != nil {
			return result, err
		}
		if transport.target != carrier.DebugTarget {
			return result, errors.New("ANDROID_REQUESTED_WIRELESS_CARRIER_NOT_VERIFIED")
		}
		user, err := p.currentUser(ctx, transport)
		if err != nil || user != providers.BindingString(r, "androidUserId") {
			return result, errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
		}
		result.Binding = map[string]any{"androidTransportId": transport.id, "debugTarget": carrier.DebugTarget}
		return result, nil
	case "wireless_native":
		transport, err := p.verifiedWirelessTransport(ctx, r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		result, err := p.nativeProviderOnTransport(transport).ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"))
		if err == nil {
			err = p.verifyWirelessTransport(ctx, r, transport)
		}
		if err == nil {
			result.Binding["androidTransportId"] = transport.id
			result.Binding["debugTarget"] = transport.target
		}
		return result, err
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}
