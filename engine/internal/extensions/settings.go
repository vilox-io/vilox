package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	Values []SettingValue `json:"values"`
}

func (m Manager) ListForScope(ctx context.Context, workspaceID string) ([]Installed, error) {
	if workspaceID != "" {
		return m.WorkspacePlugins(ctx, workspaceID)
	}
	return m.List()
}

func (m Manager) declaredPlugin(ctx context.Context, workspaceID, id string) (Installed, error) {
	if !identifier.MatchString(id) {
		return Installed{}, errors.New("PLUGIN_NOT_FOUND")
	}
	plugins, err := m.ListForScope(ctx, workspaceID)
	if err != nil {
		return Installed{}, err
	}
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
	if workspace == "" {
		path, err := pluginSettingsPath(plugin)
		if err != nil {
			return nil, 0, err
		}
		data, err := readSettingsFile(path)
		return data, 0, err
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
	plugin, err := m.declaredPlugin(ctx, workspaceID, id)
	if err != nil {
		return Settings{}, err
	}
	if len(plugin.Settings) == 0 {
		return Settings{}, errors.New("PLUGIN_SETTINGS_NOT_DECLARED")
	}
	stored, _, err := m.readSettings(ctx, workspaceID, plugin)
	if err != nil {
		return Settings{}, err
	}
	return settingValues(plugin.Settings, stored), nil
}

// Workspace overrides are private to that workspace and never merge with
// a user-level file. An unscoped invocation uses the local plugin settings.
func (m Manager) SetSettings(ctx context.Context, workspaceID, id string, values map[string]string) (Settings, error) {
	plugin, err := m.declaredPlugin(ctx, workspaceID, id)
	if err != nil {
		return Settings{}, err
	}
	if len(plugin.Settings) == 0 {
		return Settings{}, errors.New("PLUGIN_SETTINGS_NOT_DECLARED")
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
	if workspaceID != "" {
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
	path, err := pluginSettingsPath(plugin)
	if err != nil {
		return Settings{}, err
	}
	raw, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return Settings{}, err
	}
	if err := writeSettingsFile(path, raw); err != nil {
		return Settings{}, err
	}
	return settingValues(plugin.Settings, stored), nil
}

func (m Manager) settingsEnvironment(ctx context.Context, plugin Installed) (string, error) {
	if len(plugin.Settings) == 0 {
		return "", nil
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
	if m.WorkspaceID == "" {
		return "", nil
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

func pluginSettingsPath(plugin Installed) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if plugin.SettingsPath != "" {
		return filepath.Join(home, strings.TrimPrefix(plugin.SettingsPath, "~/")), nil
	}
	return filepath.Join(home, ".vilox", plugin.ID, "config.json"), nil
}

func readSettingsFile(path string) (map[string]json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	stored := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &stored); err != nil || stored == nil {
		return nil, errors.New("PLUGIN_SETTINGS_INVALID")
	}
	return stored, nil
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

func writeSettingsFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(temp, 0600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
