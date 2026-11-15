package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Provider struct{ *providers.PlatformProvider }

func New(tool string, r *providers.AgentRegistry) *Provider {
	p := &Provider{&providers.PlatformProvider{Name: "android", Tool: tool, Registry: r}}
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
	state, e := transport.run(ctx, []string{"get-state"}, 5*time.Second)
	if e != nil || strings.TrimSpace(string(state)) != "device" {
		return r, errors.New("ANDROID_DEBUG_TRUST_REQUIRED")
	}
	if e = transport.verify(ctx); e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_PREPARATION_TRANSPORT_UNCONFIRMED", BeforeEffect: true, Cause: e}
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
	if e = transport.verify(ctx); e != nil {
		return r, e
	}
	if observedUser, err := p.currentUser(ctx, transport); err != nil || observedUser != user {
		return r, errors.New("ANDROID_PREPARATION_USER_CHANGED")
	}
	providers.AddStep(&r, "configure", "private_material")
	if installedHash == hash {
		providers.AddStep(&r, "verify_installation")
	} else {
		providers.AddStep(&r, "install_create", "package_install_session")
		providers.AddStep(&r, "install_write")
		providers.AddStep(&r, "install_commit")
	}
	providers.AddStep(&r, "app_command", "android_app_command")
	providers.AddStep(&r, "bootstrap")
	// Retire the exact host producer before inspecting the remote generation.
	// Its exit receipt is independent of whether the device process has ended.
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
	result, e := p.executeNativePreparation(ctx, r, index, transport)
	if e == nil {
		e = p.verifyPreparationIdentity(ctx, r)
	}
	return result, e
}
func (p *Provider) executeNativePreparation(ctx context.Context, r contracts.PreparationRecord, index int, transport *lifecycleTransport) (providers.PreparationResult, error) {
	var e error
	switch r.Steps[index].Kind {
	case "configure":
		snapshot, e := providers.FreezeFile(p.Registry, r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		signer, e := verifiedMobileAPKSigner(ctx, snapshot)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if signer != providers.Parameter(r, "artifactSignerSha256") {
			return providers.PreparationResult{}, errors.New("ANDROID_PREPARATION_SNAPSHOT_SIGNER_CHANGED")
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
	case "install_create", "install_write", "install_commit":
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
		// ContentProvider publishes the atomic configuration after the write FD
		// closes. Read only until the actual fields become visible; never resend.
		deadline := time.Now().Add(5 * time.Second)
		for {
			if err = p.verifyConfiguration(ctx, transport, user, config); err == nil {
				return providers.PreparationResult{Binding: map[string]any{"configurationPreparationId": r.PreparationID}}, nil
			}
			if time.Now().After(deadline) {
				return providers.PreparationResult{}, errors.New("ANDROID_CONFIGURATION_UNCONFIRMED")
			}
			select {
			case <-ctx.Done():
				return providers.PreparationResult{}, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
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
		scoped := p.nativeProviderOnTransport(transport)
		scoped.HelloFailure = func(ctx context.Context, record contracts.PreparationRecord, cause error) error {
			return p.diagnoseNativeProcess(ctx, record, transport, process, cause)
		}
		result, e := scoped.ConnectPrepared(ctx, r, index, process.Endpoint)
		if e != nil {
			// A ContentProvider query can thaw a frozen App. Preserve the kernel diagnosis.
			if errors.Is(e, errNativeProcessFrozen) {
				return result, e
			}
			// Read only the exact signed App's safe diagnostic phases, never its private bootstrap.
			raw, queryErr := transport.shell(ctx, []string{"content", "query", "--user", providers.BindingString(r, "androidUserId"), "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
			if queryErr == nil && strings.Contains(string(raw), "preparationId="+r.PreparationID) {
				result.Binding = map[string]any{"nativeDiagnostic": string(raw)}
			}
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
	if resource.Kind == "native_transport" && resource.ResourceID == r.PreparationID+":native_transport" && resource.OwnerScope == "studio" {
		p.recordNativePrecloseDiagnostic(ctx, r)
	}
	if resource.Kind == "android_app_command" {
		return p.closeAppCommand(ctx, r)
	}
	if resource.Kind == "wireless_connection" {
		return p.closeWirelessConnection(ctx, r)
	}
	if resource.Kind == "package_install_session" {
		return p.closeInstallSession(ctx, r)
	}
	if resource.Kind == "android_native_process" {
		return p.closeOwnedNativeProcess(ctx, r, r.BaseDevice)
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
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
		if err := transport.verify(ctx); err != nil {
			return result, err
		}
		result.Binding = map[string]any{"androidTransportId": transport.id, "debugTarget": carrier.DebugTarget}
		return result, nil
	case "wireless_native":
		transport, err := p.verifiedWirelessTransport(ctx, r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		scoped := p.nativeProviderOnTransport(transport)
		scoped.HelloFailure = func(ctx context.Context, record contracts.PreparationRecord, cause error) error {
			process, err := inheritedNativeProcess(record)
			if err != nil {
				return nativeProcessDiagnosisUnavailable(ctx, record, err)
			}
			return p.diagnoseNativeProcess(ctx, record, transport, process, cause)
		}
		result, err := scoped.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"))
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
