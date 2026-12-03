package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"errors"
)

func (o *Orchestrator) installOnce(ctx context.Context, r contracts.Run, d contracts.Device, h contracts.Hold, definition workersup.Definition) error {
	artifact, err := contracts.InstallArtifactFor(definition.Config, d)
	if err != nil {
		return err
	}
	if artifact == nil {
		return nil
	}
	path, e := o.Workers.ArtifactPath(artifact)
	if e != nil {
		return e
	}
	input, e := o.Authority.Input(ctx, r.WorkspaceID, h.HoldID, "", store.ID("install"), "install", map[string]any{"artifact": path, "app": frozenApp(definition, d.Platform, d.Kind)}, "")
	if e != nil {
		return e
	}
	if input.Settlement != "settled_ok" {
		return errors.New("RUN_INSTALL_NOT_COMPLETED")
	}
	return nil
}
