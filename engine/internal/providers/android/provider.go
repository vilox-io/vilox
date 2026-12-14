package android

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

type Provider struct {
	*providers.PlatformProvider
	ExecutorArtifact string
	// StateRoot is the Engine state directory. Device proxy state is stored
	// next to netplane's ports.json so it survives an Engine restart.
	StateRoot    string
	consoleLocks sync.Map
	proxyMu      sync.Mutex
	proxyPorts   map[string]int
}

func (p *Provider) ObserveCandidate(ctx context.Context, d contracts.Device, selector contracts.Selector) (providers.RawObservation, error) {
	fields := providers.CandidateFields(selector,
		"id", "text", "class", "package", "inputProtection", "enabled", "clickable", "checked",
		"focused", "label", "placeholder", "hint", "role", "selected", "editable", "scrollable")
	return p.Registry.ObserveCandidate(ctx, d, selector, fields)
}

func New(tool string, r *providers.AgentRegistry, executorArtifact string) *Provider {
	p := &Provider{
		PlatformProvider: &providers.PlatformProvider{Name: "android", Tool: tool, Registry: r},
		ExecutorArtifact: executorArtifact,
		proxyPorts:       map[string]int{},
	}
	if r != nil && r.Root != "" {
		// Registry.Root is <engine root>/preparation; proxy state belongs to
		// the Engine state root alongside netplane's ports.json.
		p.StateRoot = filepath.Dir(r.Root)
	}
	p.DialAgent = p.openNativeAgent
	p.RuntimeBoot = func(ctx context.Context, device contracts.Device, _ contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
		value, err := p.Boot(ctx, device)
		return providers.RuntimeBootIdentity{Value: value, Source: "android kernel /proc/sys/kernel/random/boot_id over verified ADB carrier"}, err
	}
	return p
}

func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	// Capture the explicit selection before defaulting: the payload default
	// and an operator-supplied artifact follow different signing contracts,
	// and only the caller's own input may carry the explicit marker.
	explicitArtifact := prep.Artifact != ""
	if prep.Artifact == "" {
		prep.Artifact = p.ExecutorArtifact
	}
	artifact, e := filepath.Abs(prep.Artifact)
	if e != nil {
		return r, e
	}
	info, e := os.Stat(artifact)
	if e != nil || !info.Mode().IsRegular() || !strings.HasSuffix(artifact, ".apk") {
		return r, &providers.PrepareError{Code: "ANDROID_EXECUTOR_APK_REQUIRED", BeforeEffect: true}
	}
	transport, e := p.pinTransport(ctx, r.BaseDevice)
	if e != nil {
		return r, e
	}
	if e = p.SetupParameters(ctx, &r, prep, artifact); e != nil {
		return r, e
	}
	if explicitArtifact {
		r.Bindings["explicitArtifact"] = artifact
	}
	user, e := p.currentUser(ctx, transport)
	if e != nil {
		return r, e
	}
	r.Bindings["androidUserId"] = user
	providers.AddStep(&r, "configure")
	providers.AddStep(&r, "wake_screen")
	providers.AddStep(&r, "hide_error_dialogs")
	providers.AddStep(&r, "install")
	providers.AddStep(&r, "app_command")
	providers.AddStep(&r, "bootstrap")
	providers.AddStep(&r, "launch", "native_launcher")
	providers.AddStep(&r, "native_connect", "native_transport")
	return r, nil
}

func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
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
		if e = p.prepareSigning(ctx, r, snapshot); e != nil {
			return providers.PreparationResult{}, e
		}
		dir := providers.PreparationDir(p.Registry, r)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return providers.PreparationResult{}, e
		}
		bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 0, providers.SystemApps(r))
		bootstrap.CommandScript, e = appCommandPath(r)
		if e != nil {
			return providers.PreparationResult{}, e
		}
		if e = p.SaveBootstrap(r, bootstrap); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{Binding: map[string]any{"artifactSnapshot": snapshot}}, nil
	case "hide_error_dialogs":
		if e = p.hideAndroidErrorDialogs(ctx, transport); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{}, nil
	case "wake_screen":
		if e = p.wakeAndroidScreen(ctx, transport); e != nil {
			return providers.PreparationResult{}, e
		}
		return providers.PreparationResult{}, nil
	case "install":
		return p.preparationInstall(ctx, r, index, transport)
	case "app_command":
		return providers.PreparationResult{}, p.prepareAppCommand(ctx, r, transport)
	case "bootstrap":
		config, raw, err := p.LoadBootstrap(r)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		user := providers.BindingString(r, "androidUserId")
		id, err := transport.currentID(ctx)
		if err != nil {
			return providers.PreparationResult{}, err
		}
		if _, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", id, "shell", "content", "write", "--user", user, "--uri", "content://dev.vilox.mobile.bootstrap/config"}, Stdin: raw}); err != nil {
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
		return providers.PreparationResult{Resources: providers.FinishedResources(r, index)}, nil
	case "native_connect":
		endpoint, e := p.waitNativeEndpoint(ctx, r, transport)
		if e != nil {
			return providers.PreparationResult{Resources: providers.FinishedResources(r, index)},
				&providers.PrepareError{Code: e.Error(), BeforeEffect: true, Cause: e}
		}
		result, e := p.nativeProviderOnTransport(transport).ConnectPrepared(ctx, r, index, endpoint)
		if e != nil {
			return result, e
		}
		if result.Device.SessionID == "" {
			return result, errors.New("empty native session")
		}
		return result, nil
	default:
		return providers.PreparationResult{}, errors.New("UNKNOWN_PREPARATION_STEP")
	}
}

func (p *Provider) hideAndroidErrorDialogs(ctx context.Context, transport *lifecycleTransport) error {
	if _, err := transport.shell(ctx, []string{"settings", "put", "global", "hide_error_dialogs", "1"}); err != nil {
		return err
	}
	return nil
}

func (p *Provider) wakeAndroidScreen(ctx context.Context, transport *lifecycleTransport) error {
	if _, err := transport.shell(ctx, []string{"settings", "put", "global", "stay_on_while_plugged_in", "7"}); err != nil {
		return err
	}
	if _, err := transport.shell(ctx, []string{"input", "keyevent", "KEYCODE_WAKEUP"}); err != nil {
		return err
	}
	if _, err := transport.shell(ctx, []string{"wm", "dismiss-keyguard"}); err != nil {
		return err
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
