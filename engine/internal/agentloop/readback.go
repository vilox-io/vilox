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
		// Plugin enablement is stored in the workspace plugin selection.
		query = "plugin.list"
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
		if len(params) != 1 || document["workspaceId"] != workspace {
			return nil, mismatch
		}
		bindings, ok := document["bindings"].(map[string]any)
		if !ok {
			return nil, mismatch
		}
		roles := map[string]string{"bindGenerate": "generate", "bindDecide": "decide", "bindVision": "vision"}
		for field, raw := range params {
			role, known := roles[field]
			expected, isString := raw.(string)
			if !known || !isString {
				return nil, mismatch
			}
			expected = strings.TrimSpace(expected)
			if role == "generate" && expected == "" {
				return nil, mismatch
			}
			actual, exists := bindings[role]
			if expected == "" {
				if exists {
					value, isString := actual.(string)
					if !isString || value != "" {
						return nil, mismatch
					}
				}
				continue
			}
			value, isString := actual.(string)
			if !exists || !isString || value != expected {
				return nil, mismatch
			}
		}
		// Keep connection headers and credentials out of the receipt.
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
		pluginID, ok := params["pluginId"].(string)
		if !ok {
			return nil, mismatch
		}
		enabled, ok := params["enabled"].(bool)
		if !ok {
			return nil, mismatch
		}
		items, _ := value.([]any)
		for _, item := range items {
			plugin, _ := item.(map[string]any)
			id, idOK := plugin["id"].(string)
			state, stateOK := plugin["enabled"].(bool)
			if idOK && stateOK && id == pluginID && state == enabled {
				return map[string]any{"pluginId": id, "enabled": state, "verified": true}, nil
			}
		}
	}
	return nil, mismatch
}

func (s *Service) verifyLabInstall(ctx context.Context, workspace string, result any, params map[string]any) error {
	mismatch := errors.New("AGENT_SETTING_NOT_CONFIRMED")
	receipt, ok := result.(map[string]any)
	if !ok {
		return mismatch
	}
	installed, _ := receipt["workspace"].(map[string]any)
	workspaceID := stringValue(installed["workspaceId"])
	if workspaceID == "" || workspaceID != workspace || strings.TrimSpace(stringValue(installed["exampleCase"])) == "" {
		return mismatch
	}
	raw, err := s.Call(ctx, workspace, "workspace.list", map[string]any{})
	if err != nil {
		return err
	}
	value, err := jsonValue(raw)
	if err != nil {
		return mismatch
	}
	items, _ := value.([]any)
	for _, item := range items {
		listed, _ := item.(map[string]any)
		if stringValue(listed["workspaceId"]) != workspaceID {
			continue
		}
		apps, _ := listed["apps"].(map[string]any)
		for _, platform := range stringSlice(params["platforms"]) {
			if strings.TrimSpace(stringValue(apps[platform])) == "" {
				return mismatch
			}
		}
		return nil
	}
	return mismatch
}
