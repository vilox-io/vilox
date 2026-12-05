package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) workspaceRecord(ctx context.Context, workspace string) (contracts.Workspace, error) {
	return o.Workspace(ctx, workspace)
}
