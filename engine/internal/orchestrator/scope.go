package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"strings"
)

func networkRules(ctx context.Context, d workersup.Definition, t workersup.ManifestTest) ([]netplane.Rule, error) {
	var value any = []any{}
	if t.Options.Network.Scope != "" {
		if scopes, ok := d.Config["mockScopes"].(map[string]any); ok {
			var exists bool
			value, exists = scopes[t.Options.Network.Scope]
			if !exists {
				return nil, errors.New("FROZEN_MOCK_SCOPE_MISSING")
			}
		} else if d.Config["rules"] != nil {
			value = d.Config["rules"]
		} else {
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
func frozenApp(d workersup.Definition, platform string) string {
	snapshot, _ := d.Config["workspaceSnapshot"].(map[string]any)
	apps, _ := snapshot["apps"].(map[string]any)
	app, _ := apps[platform].(string)
	return app
}
func resetArtifact(o *Orchestrator, d workersup.Definition, platform string) string {
	assets, _ := d.Config["frozenInstallArtifacts"].(map[string]any)
	asset, _ := assets[platform].(map[string]any)
	if asset == nil {
		return ""
	}
	path, e := o.Workers.ArtifactPath(asset)
	if e != nil {
		return ""
	}
	return path
}
