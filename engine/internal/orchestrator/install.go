package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"errors"
)

func (o *Orchestrator) installOnce(ctx context.Context, r contracts.Run, d contracts.Device, h contracts.Hold, definition workersup.Definition) error {
	assets, _ := definition.Config["frozenInstallArtifacts"].(map[string]any)
	value, exists := assets[d.Platform]
	if !exists {
		return nil
	}
	artifact, ok := value.(map[string]any)
	if !ok {
		return errors.New("INVALID_FROZEN_INSTALL_ARTIFACT")
	}
	path, e := o.Workers.ArtifactPath(artifact)
	if e != nil {
		return e
	}
	input, e := o.Authority.Input(ctx, r.WorkspaceID, h.HoldID, "", store.ID("install"), "install", map[string]any{"artifact": path, "app": frozenApp(definition, d.Platform)}, "")
	if e != nil {
		return e
	}
	if input.Settlement != "settled_ok" {
		return errors.New("RUN_INSTALL_NOT_COMPLETED")
	}
	return nil
}
