package orchestrator

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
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
// decrypt TLS: mock rules, capture hosts, environment overrides and tests that
// assert network facts all imply capture. A cell with none of those only uses
// the UI and must run without the capture CA.
func captureInUse(w contracts.Workspace, t workersup.ManifestTest, rules []netplane.Rule) bool {
	if len(rules) > 0 || t.Options.Network.Scope != "" || t.Options.Network.Environment != nil {
		return true
	}
	if len(w.CaptureHosts) > 0 || w.NetworkEnvironment != nil {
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
func resetArtifact(definition workersup.Definition, device contracts.Device, workspaceRoot, appPath string) string {
	if appPath != "" {
		if filepath.IsAbs(appPath) {
			return appPath
		}
		return filepath.Join(workspaceRoot, appPath)
	}
	run, _ := definition.Config["run"].(map[string]any)
	install, _ := run["install"].(map[string]any)
	targets, _ := install["targets"].([]any)
	selected := ""
	for _, value := range targets {
		target, _ := value.(map[string]any)
		platform, _ := target["platform"].(string)
		if platform != device.Platform {
			continue
		}
		kinds, _ := target["runtimeKinds"].([]any)
		matches := false
		for _, kind := range kinds {
			if kind == device.Kind {
				matches = true
			}
		}
		if !matches {
			continue
		}
		path, _ := target["path"].(string)
		if path == "" || selected != "" {
			return ""
		}
		selected = path
	}
	if selected == "" {
		return ""
	}
	if filepath.IsAbs(selected) {
		return selected
	}
	return filepath.Join(workspaceRoot, selected)
}
