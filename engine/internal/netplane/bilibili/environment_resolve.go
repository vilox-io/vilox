package bilibili

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type EnvironmentResolveInput struct {
	RemoteConfig
	Environment string            `json:"environment"`
	HostsPath   string            `json:"hostsPath,omitempty"`
	HostsText   *string           `json:"hostsText,omitempty"`
	Overrides   map[string]string `json:"overrides,omitempty"`
	Color       string            `json:"color,omitempty"`
}

// ResolveEnvironment fetches hosts for environments with a verified Hassan
// path, reuses a previously cached snapshot for environments without one, and
// writes the resulting immutable snapshot to the per-user cache.
func ResolveEnvironment(ctx context.Context, client RemoteClient, input EnvironmentResolveInput) (EnvironmentPlan, error) {
	cachePath, err := environmentCachePath(input.Environment)
	if err != nil {
		return EnvironmentPlan{}, err
	}
	if input.HostsText != nil {
		plan, err := PlanEnvironment(EnvironmentInput{Environment: input.Environment, HostsText: input.HostsText, Overrides: input.Overrides, Color: input.Color})
		if err != nil {
			return EnvironmentPlan{}, err
		}
		return plan, writeEnvironmentCache(cachePath, plan.Cache)
	}
	if input.HostsPath != "" || input.Environment == "uat" || input.Environment == "pre" {
		if client.Config.BaseURL == "" {
			client.Config.BaseURL = "http://hassan.bilibili.co"
		}
		plan, err := client.HassanHosts(ctx, HassanFetchInput{Environment: input.Environment, HostsPath: input.HostsPath, Overrides: input.Overrides, Color: input.Color})
		if err != nil {
			return EnvironmentPlan{}, err
		}
		return plan, writeEnvironmentCache(cachePath, plan.Cache)
	}
	cached, err := readEnvironmentCache(cachePath)
	if err != nil {
		return EnvironmentPlan{}, err
	}
	if cached != nil {
		return PlanEnvironment(EnvironmentInput{Environment: input.Environment, Cached: cached, Overrides: input.Overrides, Color: input.Color})
	}
	return PlanEnvironment(EnvironmentInput{Environment: input.Environment, Overrides: input.Overrides, Color: input.Color})
}

func environmentCachePath(environment string) (string, error) {
	if environment != "fat1" && environment != "uat" && environment != "pre" && environment != "prod" {
		return "", errors.New("BILIBILI_ENVIRONMENT_UNSUPPORTED")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "bilibili", "hosts", environment+".json"), nil
}

func readEnvironmentCache(path string) (*HostSnapshot, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snapshot HostSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func writeEnvironmentCache(path string, snapshot *HostSnapshot) error {
	if snapshot == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
