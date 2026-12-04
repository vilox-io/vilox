package bilibili

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type ConfigUpdate struct {
	FawkesToken *string `json:"fawkesToken"`
	FawkesUser  *string `json:"fawkesUser"`
	ZhiliaoKey  *string `json:"zhiliaoKey"`
}

type ConfigStatus struct {
	FawkesToken bool `json:"fawkesToken"`
	FawkesUser  bool `json:"fawkesUser"`
	ZhiliaoKey  bool `json:"zhiliaoKey"`
}

func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "bilibili", "config.json"), nil
}

func configStatus(config pluginConfig) ConfigStatus {
	return ConfigStatus{
		FawkesToken: config.FawkesToken != "",
		FawkesUser:  config.FawkesUser != "",
		ZhiliaoKey:  config.ZhiliaoKey != "",
	}
}

func SetConfig(input ConfigUpdate) (ConfigStatus, error) {
	config, err := loadConfig()
	if err != nil {
		return ConfigStatus{}, err
	}
	if input.FawkesToken != nil {
		config.FawkesToken = *input.FawkesToken
	}
	if input.FawkesUser != nil {
		config.FawkesUser = *input.FawkesUser
	}
	if input.ZhiliaoKey != nil {
		config.ZhiliaoKey = *input.ZhiliaoKey
	}
	path, err := configPath()
	if err != nil {
		return ConfigStatus{}, err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return ConfigStatus{}, err
	}
	if err := writeFileAtomic(path, raw); err != nil {
		return ConfigStatus{}, err
	}
	return configStatus(config), nil
}

func GetConfig() (ConfigStatus, error) {
	config, err := loadConfig()
	if err != nil {
		return ConfigStatus{}, err
	}
	return configStatus(config), nil
}
