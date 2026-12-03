package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"strings"
)

func frozenMockScopes(config map[string]any) (map[string]any, error) {
	if _, exists := config["rules"]; exists {
		return nil, errors.New("UNSCOPED_MOCK_RULES_UNSUPPORTED")
	}
	value, exists := config["mockScopes"]
	if !exists {
		return nil, nil
	}
	scopes, ok := value.(map[string]any)
	if !ok || scopes == nil {
		return nil, errors.New("INVALID_FROZEN_MOCK_SCOPES")
	}
	for scope, value := range scopes {
		rules, ok := value.([]any)
		if strings.TrimSpace(scope) == "" || !ok || rules == nil {
			return nil, errors.New("INVALID_FROZEN_MOCK_SCOPES")
		}
		for _, value := range rules {
			if rule, ok := value.(map[string]any); !ok || rule == nil {
				return nil, errors.New("INVALID_FROZEN_MOCK_SCOPES")
			}
		}
	}
	return scopes, nil
}

func networkRules(ctx context.Context, d workersup.Definition, t workersup.ManifestTest) ([]netplane.Rule, error) {
	scopes, err := frozenMockScopes(d.Config)
	if err != nil {
		return nil, err
	}
	var value any = []any{}
	if t.Options.Network.Scope != "" {
		var exists bool
		value, exists = scopes[t.Options.Network.Scope]
		if !exists {
			return nil, errors.New("FROZEN_MOCK_SCOPE_MISSING")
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

func requiresNetwork(t workersup.ManifestTest) bool {
	for _, raw := range t.Options.Requires {
		var source string
		if json.Unmarshal(raw, &source) == nil && source == "network" {
			return true
		}
		var ob struct {
			Source   string
			Required *bool
		}
		if json.Unmarshal(raw, &ob) == nil && ob.Source == "network" && (ob.Required == nil || *ob.Required) {
			return true
		}
	}
	return false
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
func resetArtifact(o *Orchestrator, definition workersup.Definition, device contracts.Device) string {
	asset, err := contracts.InstallArtifactFor(definition.Config, device)
	if err != nil || asset == nil {
		return ""
	}
	path, err := o.Workers.ArtifactPath(asset)
	if err != nil {
		return ""
	}
	return path
}
