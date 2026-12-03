package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (o *Orchestrator) workspaceRecord(ctx context.Context, workspace string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, err := o.Store.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return w, err
	}
	if w.WorkspaceID != workspace {
		return w, errors.New("WORKSPACE_SCOPE_MISMATCH")
	}
	return w, nil
}
