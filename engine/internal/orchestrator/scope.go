package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

func declaredMockScopes(config map[string]any) (map[string]any, error) {
	if _, exists := config["rules"]; exists {
		return nil, errors.New("UNSCOPED_MOCK_RULES_UNSUPPORTED")
	}
	value, exists := config["mockScopes"]
	if !exists {
		return nil, nil
	}
	scopes, ok := value.(map[string]any)
	if !ok || scopes == nil {
		return nil, errors.New("INVALID_MOCK_SCOPES")
	}
	for scope, value := range scopes {
		rules, ok := value.([]any)
		if strings.TrimSpace(scope) == "" || !ok || rules == nil {
			return nil, errors.New("INVALID_MOCK_SCOPES")
		}
		for _, value := range rules {
			if rule, ok := value.(map[string]any); !ok || rule == nil {
				return nil, errors.New("INVALID_MOCK_SCOPES")
			}
		}
	}
	return scopes, nil
}

func networkRules(ctx context.Context, d workersup.Definition, t workersup.ManifestTest) ([]netplane.Rule, error) {
	scopes, err := declaredMockScopes(d.Config)
	if err != nil {
		return nil, err
	}
	var value any = []any{}
	if t.Options.Network.Scope != "" {
		var exists bool
		value, exists = scopes[t.Options.Network.Scope]
		if !exists {
			return nil, errors.New("MOCK_SCOPE_MISSING")
		}
	}
	resolved, e := substitute(value, t.Options.Network.Vars)
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(resolved)
	if e != nil {
		return nil, e
	}
	var rules []netplane.Rule
	if e = json.Unmarshal(raw, &rules); e != nil {
		return nil, e
	}
	if e = netplane.ValidateRules(ctx, rules); e != nil {
		return nil, e
	}
	return rules, nil
}

func testCaptureDeclared(t workersup.ManifestTest) bool {
	if t.Options.Network.Scope != "" || networkEnvironmentEffective(t.Options.Network.Environment) {
		return true
	}
	for _, requirement := range t.Options.Requires {
		switch value := requirement.(type) {
		case string:
			if value == "network" {
				return true
			}
		case map[string]any:
			if value["source"] == "network" {
				return true
			}
		}
	}
	return false
}

func networkEnvironmentEffective(environment *contracts.NetworkEnvironment) bool {
	return environment != nil &&
		(len(environment.HostsOverrides) != 0 || len(environment.RequestHeaderOverrides) != 0 || len(environment.UpstreamCAs) != 0)
}

// Decide once per device, before any app can send its first request. An
// optional test may share a proxy with other tests, but never requires one
// solely because its workspace has capture URLs or environment overrides.
func batchCaptureInUse(ctx context.Context, n *netplane.Netplane, deviceID string, batch []*queuedCell) (bool, error) {
	if n.DeviceProxy(deviceID) != "" {
		return true, nil
	}
	inheritWorkspace := false
	for _, item := range batch {
		if len(item.state.sceneRules) != 0 || testCaptureDeclared(item.test) {
			return true, nil
		}
		if !item.test.Options.Network.ProxyOptional {
			inheritWorkspace = true
		}
	}
	return n.RunCaptureConfigured(ctx, batch[0].state.workspace, inheritWorkspace)
}

func substitute(v any, vars map[string]any) (any, error) {
	switch x := v.(type) {
	case string:
		for key, value := range vars {
			if strings.Contains(x, "{{"+key+"}}") {
				text, ok := value.(string)
				if !ok {
					b, e := json.Marshal(value)
					if e != nil {
						return nil, e
					}
					text = string(b)
				}
				x = strings.ReplaceAll(x, "{{"+key+"}}", text)
			}
		}
		if strings.Contains(x, "{{") {
			return nil, errors.New("UNRESOLVED_MOCK_VARIABLE")
		}
		return x, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			resolved, e := substitute(item, vars)
			if e != nil {
				return nil, e
			}
			out[i] = resolved
		}
		return out, nil
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			resolved, e := substitute(item, vars)
			if e != nil {
				return nil, e
			}
			out[k] = resolved
		}
		return out, nil
	default:
		return x, nil
	}
}

func frozenApp(d workersup.Definition, platform, kind string) string {
	snapshot, _ := d.Config["workspaceSnapshot"].(map[string]any)
	apps, _ := snapshot["apps"].(map[string]any)
	if app, _ := apps[platform+":"+kind].(string); app != "" {
		return app
	}
	app, _ := apps[platform].(string)
	return app
}

func configuredAppID(definition workersup.Definition, platform string) string {
	apps, _ := definition.Config["app"].(map[string]any)
	platformApp, _ := apps[platform].(map[string]any)
	id, _ := platformApp["id"].(string)
	return id
}

// declaredArtifact reads the artifact the project configuration declares for
// this device from vilox.config.ts's app block. The declaration sits next to
// the App id because both describe the same tested application: the id is
// what the device resolves, the artifact is the build the workspace produces.
// A string applies to every runtime kind; an object distinguishes simulator
// and physical builds because iOS produces a different artifact for each.
// Ambiguity — an object without an entry for the device's kind — resolves to
// no artifact rather than guessing, because a wrong artifact cover-installs
// over whatever the device carries.
func declaredArtifact(definition workersup.Definition, device contracts.Device) string {
	return declaredArtifactForApp(definition, device, frozenApp(definition, device.Platform, device.Kind))
}

func declaredArtifactForApp(definition workersup.Definition, device contracts.Device, appID string) string {
	if appID == "" || configuredAppID(definition, device.Platform) != appID {
		return ""
	}
	apps, _ := definition.Config["app"].(map[string]any)
	platformApp, _ := apps[device.Platform].(map[string]any)
	declaration, exists := platformApp["artifact"]
	if !exists {
		return ""
	}
	if path, _ := declaration.(string); path != "" {
		return path
	}
	kinds, _ := declaration.(map[string]any)
	path, _ := kinds[device.Kind].(string)
	return path
}

func resetArtifact(definition workersup.Definition, device contracts.Device, workspaceRoot, appPath, appID string) string {
	if appID == "" {
		return ""
	}
	configured := configuredAppID(definition, device.Platform)
	if configured != "" && configured != appID {
		return ""
	}
	selected := ""
	defaultApp := frozenApp(definition, device.Platform, device.Kind)
	ownsRunArtifact := configured == appID || configured == "" && defaultApp == appID
	if appPath != "" && ownsRunArtifact {
		selected = appPath
	} else {
		selected = declaredArtifactForApp(definition, device, appID)
	}
	if selected == "" {
		return ""
	}
	if filepath.IsAbs(selected) {
		return selected
	}
	return filepath.Join(workspaceRoot, selected)
}
