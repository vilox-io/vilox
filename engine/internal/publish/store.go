package publish

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	corestore "github.com/vilox-io/vilox/engine/internal/store"
)

type WorkspaceStore interface {
	GetInWorkspace(context.Context, string, string, string, any) (int64, error)
}

func ResolveWorkspaceConfig(ctx context.Context, store WorkspaceStore, workspaceID string) (Config, error) {
	if store == nil || workspaceID == "" {
		return Config{}, ErrWorkspaceConfigMissing
	}
	var workspace contracts.Workspace
	if _, err := store.GetInWorkspace(ctx, "workspace", workspaceID, workspaceID, &workspace); err != nil {
		if errors.Is(err, corestore.ErrNotFound) {
			return Config{}, ErrWorkspaceConfigMissing
		}
		return Config{}, err
	}
	raw, exists := workspace.Policy["publish"]
	if !exists {
		return Config{}, ErrWorkspaceConfigMissing
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return Config{}, err
	}
	var config struct {
		Repository string `json:"repository"`
		Branch     string `json:"branch"`
	}
	if err := json.Unmarshal(body, &config); err != nil {
		return Config{}, err
	}
	return Config{Repository: config.Repository, Branch: config.Branch}, nil
}
