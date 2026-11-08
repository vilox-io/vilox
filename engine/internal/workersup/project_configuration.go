package workersup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// ProjectRunConfiguration is an admission snapshot of the effective project run
// policy and the configuration sources that produced it. It is independent of
// test registration; Engine freezes it in its exploration definition.
type ProjectRunConfiguration struct {
	Run         map[string]any    `json:"run"`
	SourceGraph map[string]string `json:"sourceGraph"`
	Hash        string            `json:"hash"`
}

func (s *Supervisor) ProjectRunConfiguration(ctx context.Context, workspace, root string) (configuration ProjectRunConfiguration, resultErr error) {
	dir := filepath.Join(s.Store.Root, "jobs", store.ID("project-config"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return configuration, err
	}
	cleanupAllowed := true
	defer func() {
		if cleanupAllowed {
			resultErr = errors.Join(resultErr, os.RemoveAll(dir))
		}
	}()
	input := filepath.Join(dir, "input.json")
	output := filepath.Join(dir, "configuration.json")
	body, err := json.Marshal(map[string]any{"root": root})
	if err != nil {
		return configuration, err
	}
	if err = os.WriteFile(input, body, 0600); err != nil {
		return configuration, err
	}
	// This deadline belongs to the configuration compiler process, matching
	// collection. It never becomes an exploration or model decision deadline.
	if _, err = s.execute(ctx, []string{"project-config", input, output}, nil, 2*time.Minute); err != nil {
		cleanupAllowed = !errors.Is(err, ErrWorkerGroupUnconfirmed)
		return configuration, err
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		return configuration, err
	}
	if err = contracts.DecodeJSON(raw, &configuration); err != nil {
		return ProjectRunConfiguration{}, err
	}
	digest, err := SnapshotHash(raw)
	if err != nil || configuration.Run == nil || configuration.SourceGraph == nil || configuration.Hash != digest {
		return ProjectRunConfiguration{}, errors.New("PROJECT_RUN_CONFIG_INVALID")
	}
	return configuration, nil
}
