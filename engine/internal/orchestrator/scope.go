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

// captureInUse reports whether one cell's declared behavior needs the proxy to
// decrypt TLS: declared mock scopes, network facts, capture hosts and network
// environment overrides all imply capture. A cell with none of those only uses
// the UI and must run without the capture CA.
func captureInUse(w contracts.Workspace, t workersup.ManifestTest, rules []netplane.Rule) bool {
	if len(rules) > 0 || testCaptureDeclared(t) {
		return true
	}
	if len(w.CaptureHosts) > 0 || networkEnvironmentEffective(w.NetworkEnvironment) {
		return true
	}
	return false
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

// batchCaptureInUse reports whether any runnable cell of this device batch
// needs the capture plane. Capture is batch-scoped — one device proxy, reverse
// forward and Mac system proxy per batch — so a single network-dependent cell
// is enough to require the session for the whole batch. Only a batch whose
// every cell uses nothing but the UI may run without taking over the proxy.
//
// The decision intentionally does not compile every cell's scoped mock rules:
// Network.Scope is itself the declaration that this cell consumes those rules,
// and collection has already rejected a missing scope. Manifest signals decide
// only the per-cell part; workspace capture hosts, enabled scene rules and
// effective environment overrides come from netplane's durable configuration
// loader so the batch uses the same facts capture startup would use.
func batchCaptureInUse(ctx context.Context, n *netplane.Netplane, deviceID string, batch []*queuedCell) (bool, error) {
	if n == nil {
		return false, nil
	}
	if n.DeviceProxy(deviceID) != "" {
		return true, nil
	}
	configured, err := n.RunCaptureConfigured(ctx, batch[0].state.workspace)
	if err != nil {
		return false, err
	}
	if configured {
		return true, nil
	}
	for _, item := range batch {
		if testCaptureDeclared(item.test) {
			return true, nil
		}
	}
	return false, nil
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

func resetArtifact(definition workersup.Definition, device contracts.Device, workspaceRoot, appPath string) string {
	selected := ""
	if appPath != "" {
		selected = appPath
	} else {
		selected = declaredArtifact(definition, device)
	}
	if selected == "" {
		return ""
	}
	if filepath.IsAbs(selected) {
		return selected
	}
	return filepath.Join(workspaceRoot, selected)
}
