package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

type storedSetting struct {
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// Legacy strings have no trustworthy write-time declaration. Only an
// explicit replacement can make such a value visible.
func (s *storedSetting) UnmarshalJSON(data []byte) error {
	*s = storedSetting{Secret: true}
	if data[0] == '"' {
		return json.Unmarshal(data, &s.Value)
	}
	type record storedSetting
	return json.Unmarshal(data, (*record)(s))
}

type storedSettings map[string]storedSetting

func settingChanges(declared []Setting, values map[string]string) (storedSettings, error) {
	changes := make(storedSettings, len(values))
	for _, setting := range declared {
		if value, ok := values[setting.Key]; ok {
			changes[setting.Key] = storedSetting{Value: value, Secret: setting.Secret}
		}
	}
	if len(changes) != len(values) {
		return nil, errors.New("PLUGIN_SETTING_UNKNOWN")
	}
	return changes, nil
}

func (stored storedSettings) apply(changes storedSettings) storedSettings {
	if stored == nil {
		stored = make(storedSettings)
	}
	for key, change := range changes {
		if change.Value == "" {
			delete(stored, key)
		} else {
			stored[key] = change
		}
	}
	return stored
}

func (stored storedSettings) project(declared []Setting) []contracts.PluginSettingValue {
	result := make([]contracts.PluginSettingValue, 0, len(declared))
	for _, setting := range declared {
		entry := stored[setting.Key]
		item := contracts.PluginSettingValue{Key: setting.Key, Set: entry.Value != ""}
		if item.Set && !entry.Secret && !setting.Secret {
			item.Value = entry.Value
		}
		result = append(result, item)
	}
	return result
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

func (m Manager) readPrivateSettings(ctx context.Context, workspace string, plugin Installed) (storedSettings, int64, error) {
	if strings.TrimSpace(workspace) == "" {
		return nil, 0, errors.New("WORKSPACE_REQUIRED")
	}
	if m.WorkspaceStore == nil {
		return nil, 0, errors.New("WORKSPACE_REQUIRED")
	}
	data := storedSettings{}
	revision, err := m.WorkspaceStore.GetInWorkspace(ctx, pluginSettingsKind, workspace+":"+plugin.ID, workspace, &data)
	if errors.Is(err, store.ErrNotFound) {
		return data, 0, nil
	}
	return data, revision, err
}

func (m Manager) effectiveSettings(ctx context.Context, workspaceID string, plugin Installed) (string, storedSettings, error) {
	accountID, account, bound, err := m.workspaceAccount(ctx, plugin.ID, workspaceID)
	if err != nil || bound {
		return accountID, account.Values, err
	}
	stored, _, err := m.readPrivateSettings(ctx, workspaceID, plugin)
	return "", stored, err
}

// ReadSettings reports only presence for protected values.
func (m Manager) ReadSettings(ctx context.Context, workspaceID, id string) (contracts.PluginSettings, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, id)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	accountID, stored, err := m.effectiveSettings(ctx, workspaceID, plugin)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	return contracts.PluginSettings{AccountID: accountID, Values: stored.project(plugin.Settings)}, nil
}

// Settings are stored only in the specified workspace.
func (m Manager) SetSettings(ctx context.Context, workspaceID, id string, values map[string]string) (contracts.PluginSettings, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, id)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	changes, err := settingChanges(plugin.Settings, values)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	accountID, _, _, err := m.workspaceAccount(ctx, plugin.ID, workspaceID)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	if accountID != "" {
		return contracts.PluginSettings{}, errors.New("PLUGIN_SETTINGS_ACCOUNT_BOUND")
	}
	stored, revision, err := m.readPrivateSettings(ctx, workspaceID, plugin)
	if err != nil {
		return contracts.PluginSettings{}, err
	}
	stored = stored.apply(changes)
	doc := store.Doc{Kind: pluginSettingsKind, ID: workspaceID + ":" + plugin.ID, Workspace: workspaceID, Value: stored}
	if revision == 0 {
		doc.CreateOnly = true
	} else {
		doc.Expected = &revision
	}
	if err := m.WorkspaceStore.Batch(ctx, []store.Doc{doc}, "plugin.settings.changed", plugin.ID, nil); err != nil {
		return contracts.PluginSettings{}, err
	}
	return contracts.PluginSettings{Values: stored.project(plugin.Settings)}, nil
}

func (m Manager) settingsEnvironment(ctx context.Context, plugin Installed) (string, error) {
	if len(plugin.Settings) == 0 {
		return "", nil
	}
	if strings.TrimSpace(m.WorkspaceID) == "" {
		return "", errors.New("WORKSPACE_REQUIRED")
	}
	_, stored, err := m.effectiveSettings(ctx, m.WorkspaceID, plugin)
	if err != nil {
		return "", err
	}
	if plugin.Requires != nil {
		for _, setting := range plugin.Requires.Settings {
			if setting.Required && stored[setting.Key].Value == "" {
				return "", errors.New("PLUGIN_REQUIRES_SETTING_MISSING: " + setting.Key)
			}
		}
	}
	// Only currently declared keys are visible, including after an upgrade.
	declared := make(map[string]string, len(plugin.Settings))
	for _, setting := range plugin.Settings {
		if value := stored[setting.Key].Value; value != "" {
			declared[setting.Key] = value
		}
	}
	data, err := json.Marshal(declared)
	if err != nil {
		return "", err
	}
	return "VILOX_PLUGIN_SETTINGS_JSON=" + string(data), nil
}
