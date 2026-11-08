package orchestrator

import (
	"context"
	"encoding/base64"
	"errors"
	"os"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

// FrozenAsset never consults a live author path. Both the definition envelope
// and the selected asset are verified against the already accepted snapshot.
func (o *Orchestrator) FrozenAsset(ctx context.Context, workspace string, a contracts.Attempt, assetPath string) ([]byte, error) {
	def, err := o.attemptExecutionDefinition(ctx, workspace, a)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(def.SnapshotPath)
	if err != nil {
		return nil, err
	}
	if workersup.Hash(raw) != def.SnapshotHash {
		return nil, errors.New("DEFINITION_MISMATCH")
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		return nil, err
	}
	asset, ok := snapshot.Assets[assetPath]
	if !ok || asset.Path != assetPath {
		return nil, errors.New("FROZEN_ASSET_NOT_FOUND")
	}
	body, err := base64.StdEncoding.DecodeString(asset.Base64)
	if err != nil || workersup.Hash(body) != asset.Hash {
		return nil, errors.New("DEFINITION_ASSET_MISMATCH")
	}
	return body, nil
}
