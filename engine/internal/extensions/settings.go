package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/store"
)

// SettingValue is the status of one declared setting. Value is present only
// for non-secret settings that are set.
type SettingValue struct {
	Key   string `json:"key"`
	Set   bool   `json:"set"`
	Value string `json:"value,omitempty"`
}

type Settings struct {
	AccountID string         `json:"accountId,omitempty"`
	Values    []SettingValue `json:"values"`
}

func (m Manager) ListForScope(ctx context.Context, workspaceID string) ([]Installed, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("WORKSPACE_REQUIRED")
	}
	return m.ListWorkspacePlugins(ctx, workspaceID)
}

func (m Manager) declaredPlugin(ctx context.Context, workspaceID, id string) (Installed, error) {
	if !identifier.MatchString(id) {
		return Installed{}, errors.New("PLUGIN_NOT_FOUND")
	}
	plugins, err := m.ListForScope(ctx, workspaceID)
	if err != nil {
		return Installed{}, err
	}
	return findDeclaredPlugin(plugins, id)
}

func findDeclaredPlugin(plugins []Installed, id string) (Installed, error) {
	for _, plugin := range plugins {
		if plugin.ID != id {
			continue
		}
		if plugin.Problem != "" {
			return Installed{}, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
		}
		return plugin, nil
	}
	return Installed{}, errors.New("PLUGIN_NOT_FOUND")
}

const pluginSettingsKind = "plugin_settings"

func (m Manager) readSettings(ctx context.Context, workspace string, plugin Installed) (map[string]json.RawMessage, int64, error) {
	if strings.TrimSpace(workspace) == "" {
		return nil, 0, errors.New("WORKSPACE_REQUIRED")
	}
	if m.WorkspaceStore == nil {
		return nil, 0, errors.New("WORKSPACE_REQUIRED")
	}
	data := map[string]json.RawMessage{}
	revision, err := m.WorkspaceStore.GetInWorkspace(ctx, pluginSettingsKind, workspace+":"+plugin.ID, workspace, &data)
	if errors.Is(err, store.ErrNotFound) {
		return data, 0, nil
	}
	return data, revision, err
}

// ReadSettings reports which declared settings are set. Secret values are
// never returned. Plugins without declared settings have no readable status.
func (m Manager) ReadSettings(ctx context.Context, workspaceID, id string) (Settings, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, id)
	if err != nil {
		return Settings{}, err
	}
	accountID, account, bound, err := m.workspaceAccount(ctx, plugin.ID, workspaceID)
	if err != nil {
		return Settings{}, err
	}
	if bound {
		return Settings{
			AccountID: accountID,
			Values:    accountSettingValues(plugin.Settings, account.Values),
		}, nil
	}
	stored, _, err := m.readSettings(ctx, workspaceID, plugin)
	if err != nil {
		return Settings{}, err
	}
	return settingValues(plugin.Settings, stored), nil
}

// Settings are stored only in the specified workspace.
func (m Manager) SetSettings(ctx context.Context, workspaceID, id string, values map[string]string) (Settings, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, id)
	if err != nil {
		return Settings{}, err
	}
	declared := map[string]bool{}
	for _, setting := range plugin.Settings {
		declared[setting.Key] = true
	}
	for key := range values {
		if !declared[key] {
			return Settings{}, errors.New("PLUGIN_SETTING_UNKNOWN")
		}
	}
	accountID, _, _, err := m.workspaceAccount(ctx, plugin.ID, workspaceID)
	if err != nil {
		return Settings{}, err
	}
	if accountID != "" {
		return Settings{}, errors.New("PLUGIN_SETTINGS_ACCOUNT_BOUND")
	}
	stored, revision, err := m.readSettings(ctx, workspaceID, plugin)
	if err != nil {
		return Settings{}, err
	}
	for key, value := range values {
		if value == "" {
			delete(stored, key)
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return Settings{}, err
		}
		stored[key] = raw
	}
	doc := store.Doc{Kind: pluginSettingsKind, ID: workspaceID + ":" + plugin.ID, Workspace: workspaceID, Value: stored}
	if revision == 0 {
		doc.CreateOnly = true
	} else {
		doc.Expected = &revision
	}
	if err := m.WorkspaceStore.Batch(ctx, []store.Doc{doc}, "plugin.settings.changed", plugin.ID, nil); err != nil {
		return Settings{}, err
	}
	return settingValues(plugin.Settings, stored), nil
}

func (m Manager) settingsEnvironment(ctx context.Context, plugin Installed) (string, error) {
	if len(plugin.Settings) == 0 {
		return "", nil
	}
	if strings.TrimSpace(m.WorkspaceID) == "" {
		return "", errors.New("WORKSPACE_REQUIRED")
	}
	_, account, bound, err := m.workspaceAccount(ctx, plugin.ID, m.WorkspaceID)
	if err != nil {
		return "", err
	}
	if bound {
		if plugin.Requires != nil {
			for _, setting := range plugin.Requires.Settings {
				if setting.Required && account.Values[setting.Key] == "" {
					return "", errors.New("PLUGIN_REQUIRES_SETTING_MISSING: " + setting.Key)
				}
			}
		}
		declared := map[string]string{}
		for _, setting := range plugin.Settings {
			if value := account.Values[setting.Key]; value != "" {
				declared[setting.Key] = value
			}
		}
		data, err := json.Marshal(declared)
		if err != nil {
			return "", err
		}
		return "VILOX_PLUGIN_SETTINGS_JSON=" + string(data), nil
	}
	stored, _, err := m.readSettings(ctx, m.WorkspaceID, plugin)
	if err != nil {
		return "", err
	}
	if plugin.Requires != nil {
		for _, setting := range plugin.Requires.Settings {
			var value string
			if setting.Required && (json.Unmarshal(stored[setting.Key], &value) != nil || value == "") {
				return "", errors.New("PLUGIN_REQUIRES_SETTING_MISSING: " + setting.Key)
			}
		}
	}
	// Only currently declared keys are visible, including after an upgrade.
	declared := map[string]json.RawMessage{}
	for _, setting := range plugin.Settings {
		if raw, ok := stored[setting.Key]; ok {
			declared[setting.Key] = raw
		}
	}
	data, err := json.Marshal(declared)
	if err != nil {
		return "", err
	}
	return "VILOX_PLUGIN_SETTINGS_JSON=" + string(data), nil
}

func settingValues(declared []Setting, stored map[string]json.RawMessage) Settings {
	result := Settings{Values: []SettingValue{}}
	for _, setting := range declared {
		var value string
		raw, exists := stored[setting.Key]
		set := exists && json.Unmarshal(raw, &value) == nil && value != ""
		item := SettingValue{Key: setting.Key, Set: set}
		if set && !setting.Secret {
			item.Value = value
		}
		result.Values = append(result.Values, item)
	}
	return result
}
