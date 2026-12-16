package agentloop

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

func (s *Service) verifySetting(ctx context.Context, workspace, method string, params map[string]any) (map[string]any, error) {
	var query string
	switch method {
	case "model.set":
		query = "model.get"
	case "engine.storageSet":
		query = "engine.storageStatus"
	case "plugin.enable":
		// Enabling a plugin changes the local installation. The workspace
		// inventory only contains selected packages and cannot prove this.
		query = "plugin.list"
		workspace = ""
	default:
		return nil, nil
	}
	raw, err := s.Call(ctx, workspace, query, map[string]any{})
	if err != nil {
		return nil, err
	}
	value, err := jsonValue(raw)
	if err != nil {
		return nil, err
	}
	document, _ := value.(map[string]any)
	mismatch := errors.New("AGENT_SETTING_NOT_CONFIRMED")
	switch method {
	case "model.set":
		bindings, ok := document["bindings"].(map[string]any)
		if !ok {
			return nil, mismatch
		}
		for field, role := range map[string]string{"bindGenerate": "generate", "bindDecide": "decide", "bindVision": "vision"} {
			if expected, present := params[field].(string); present && stringValue(bindings[role]) != strings.TrimSpace(expected) {
				return nil, mismatch
			}
		}
		return map[string]any{"bindings": bindings, "revision": document["revision"], "verified": true}, nil
	case "engine.storageSet":
		settings, ok := document["settings"].(map[string]any)
		if !ok {
			return nil, mismatch
		}
		for field, want := range params {
			expected, valid := contracts.JSONInteger(want)
			actual, found := contracts.JSONInteger(settings[field])
			if !valid || !found || actual != expected {
				return nil, mismatch
			}
		}
		return map[string]any{"settings": settings, "verified": true}, nil
	case "plugin.enable":
		items, _ := value.([]any)
		for _, item := range items {
			plugin, _ := item.(map[string]any)
			if plugin["id"] == params["pluginId"] && plugin["enabled"] == params["enabled"] {
				return map[string]any{"pluginId": plugin["id"], "enabled": plugin["enabled"], "verified": true}, nil
			}
		}
	}
	return nil, mismatch
}
