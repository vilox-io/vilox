package extensions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func (m Manager) declaredPlugin(id string) (Installed, error) {
	if !identifier.MatchString(id) {
		return Installed{}, errors.New("PLUGIN_NOT_FOUND")
	}
	plugins, err := m.List()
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

// ReadSettings reports which declared settings are set. Secret values are
// never returned. Plugins without declared settings have no readable status.
func (m Manager) ReadSettings(id string) (Settings, error) {
	plugin, err := m.declaredPlugin(id)
	if err != nil {
		return Settings{}, err
	}
	if len(plugin.Settings) == 0 {
		return Settings{}, errors.New("PLUGIN_SETTINGS_NOT_DECLARED")
	}
	path, err := pluginSettingsPath(plugin)
	if err != nil {
		return Settings{}, err
	}
	stored, err := readSettingsFile(path)
	if err != nil {
		return Settings{}, err
	}
	return settingValues(plugin.Settings, stored), nil
}

// SetSettings merges declared settings into the plugin's own config file and
// preserves keys the manifest does not declare, such as connection blocks the
// plugin itself reads.
func (m Manager) SetSettings(id string, values map[string]string) (Settings, error) {
	plugin, err := m.declaredPlugin(id)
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
	path, err := pluginSettingsPath(plugin)
	if err != nil {
		return Settings{}, err
	}
	stored, err := readSettingsFile(path)
	if err != nil {
		return Settings{}, err
	}
	for key, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			return Settings{}, err
		}
		stored[key] = raw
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
