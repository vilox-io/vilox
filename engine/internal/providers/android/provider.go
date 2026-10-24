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
		transport, err := p.pinLifecycleTransport(ctx, r.BaseDevice)
		if err != nil || !bootUUID.MatchString(r.BaseDevice.BootIdentity) {
			return r, &providers.PrepareError{Code: "ANDROID_WIRELESS_SOURCE_UNCONFIRMED", BeforeEffect: true, Cause: err}
		}
		user, err := p.currentUser(ctx, transport)
		if err != nil {
			return r, err
		}
		r, err = p.PlatformProvider.PlanPreparation(ctx, r, prep)
		if err != nil {
			return r, err
		}
		if r.BindingProof == nil {
			r.BindingProof = map[string]any{}
		}
		r.BindingProof["platformIdentityRef"] = r.BaseDevice.PlatformIdentityRef
		r.BindingProof["androidBootIdentity"] = r.BaseDevice.BootIdentity
		r.BindingProof["androidUserId"] = user
		return r, nil
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	info, e := os.Stat(artifact)
	if e != nil || !info.Mode().IsRegular() || !strings.HasSuffix(artifact, ".apk") {
		return r, &providers.PrepareError{Code: "ANDROID_HELPER_APK_REQUIRED", BeforeEffect: true}
	}
	transport, e := p.pinTransport(ctx, r.BaseDevice, "")
	if e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_PREPARATION_TRANSPORT_UNCONFIRMED", BeforeEffect: true, Cause: e}
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	r.BindingProof["androidTransportId"] = transport.id
	if !packageID.MatchString(providers.Parameter(r, "app")) {
		return r, errors.New("ANDROID_APP_ID_REQUIRED")
	}
	signer, e := verifiedMobileAPKSigner(ctx, artifact)
	if e != nil {
		return r, e
	}
	boot, e := transportBoot(ctx, transport)
	if e != nil {
		return r, &providers.PrepareError{Code: "ANDROID_BOOT_IDENTITY_UNCONFIRMED", BeforeEffect: true, Cause: e}
	}
	transport.boot = boot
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
	r.BindingProof["androidBootIdentity"] = boot
	r.BindingProof["androidUserId"] = user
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
		return p.preparationInstall(ctx, r, index, transport)
	case "verify_installation":
		if err := verifyMobileArtifact(ctx, r, transport); err != nil {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Binding: map[string]any{"installedArtifactHash": providers.Parameter(r, "artifactHash")}}, nil
	case "bootstrap":
		_, raw, e := p.LoadBootstrap(r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if _, e = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "shell", "content", "write", "--uri", "content://dev.vilox.mobile.bootstrap/config"}, Stdin: raw}); e != nil {
			return providers.PreparationResult{}, e
		}
		expected := sha(raw)
		committed := false
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			reply, queryErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "shell", "content", "query", "--uri", "content://dev.vilox.mobile.bootstrap/commit"}, Timeout: 2 * time.Second})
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
		if _, e = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", transport.id, "forward", "--no-rebind", "tcp:" + strconv.Itoa(port), "tcp:37191"}}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-adb-forward:"+strconv.Itoa(port), true)}, nil
	case "launch":
		user := providers.BindingString(r, "androidUserId")
		if e = p.Registry.Processes.Start(providers.ProcessKey(r), p.Tool, []string{"-t", transport.id, "shell", "am", "instrument", "--user", user, "-e", "androidUserId", user, "-w", "dev.vilox.mobile/.ViloxInstrumentation"}); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index, "owned-instrumentation:"+r.PreparationID, true)}, nil
	case "native_connect":
		result, e := p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"), providers.BindingString(r, "controllerBinding"))
		if e != nil {
			// Read only the exact signed App's safe diagnostic phases, never its private bootstrap.
			raw, queryErr := transport.shell(ctx, []string{"content", "query", "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
			if queryErr == nil && strings.Contains(string(raw), contracts.NativeSourceHashes["android"]) {
				result.Binding = map[string]any{"nativeDiagnostic": string(raw)}
			}
			return result, e
		}
		if err := transport.verify(ctx); err != nil {
			return result, err
		}
		result.Device.BootIdentity = transport.boot
		result.Device.Capabilities["boot.identity"] = contracts.Capability{Operation: "boot.identity", Status: "available", Basis: "canonical hardware kernel boot nonce read; recovery separately requires a changed nonce and closure of old producers", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion}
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
	if resource.Kind == "native_forward" {
		return p.closePreparationForward(ctx, r)
	}
	if resource.Kind == "wireless_connection" {
		return p.closeWirelessConnection(ctx, r)
	}
	if resource.Kind == "package_install_session" {
		return p.closeInstallSession(ctx, r)
	}
	if resource.Kind == "android_native_process" {
		proof, changed, err := p.processClosedAfterBoot(ctx, r)
		if changed || err != nil {
			return proof, err
		}
		return p.closeOwnedNativeProcess(ctx, r, r.BaseDevice)
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
}

func (p *Provider) executeCarrierPreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	step := r.Steps[index].Kind
	switch step {
	case "wireless_pair", "wireless_port":
		return p.PlatformProvider.ExecutePreparation(ctx, r, index)
	case "wireless_connect":
		result, err := p.PlatformProvider.ExecutePreparation(ctx, r, index)
		if err != nil {
			return result, err
		}
		carrier := r.BaseDevice
		carrier.DebugTarget = providers.Parameter(r, "address")
		carrier.BootIdentity = providers.BindingString(r, "androidBootIdentity")
		transport, err := p.pinLifecycleTransport(ctx, carrier)
		if err != nil {
			return result, err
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
	case "wireless_forward", "wireless_native":
		transport, err := p.verifiedPreparationTransport(ctx, r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		var result providers.PreparationResult
		if step == "wireless_forward" {
			port := providers.BindingInt(r, "forwardPort")
			_, err = transport.run(ctx, []string{"forward", "--no-rebind", "tcp:" + strconv.Itoa(port), "tcp:37191"}, 30*time.Second)
			if err == nil {
				result.Resources = providers.FinishedResources(r, index, "network-native-forward:"+strconv.Itoa(port), true)
			}
		} else {
			result, err = p.ConnectPrepared(ctx, r, index, providers.BindingString(r, "endpoint"), r.BaseDevice.ControllerBinding)
			if result.Device.DeviceID != "" {
				result.Device.BootIdentity = transport.boot
			}
		}
		if err == nil {
			err = p.verifyPreparationIdentity(ctx, r)
		}
		return result, err
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}
