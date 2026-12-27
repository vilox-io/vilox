package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/vilox-io/vilox/engine/internal/api"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const retentionTick = time.Hour

func interruptAbandonedRuns(ctx context.Context, db *store.Store) {
	workspaces, err := api.StorageWorkspaces(ctx, db)
	if err != nil {
		slog.Error("list workspaces for interrupted runs", "error", err)
		return
	}
	for _, workspace := range workspaces {
		if err := rundir.InterruptAbandoned(workspace.Root); err != nil {
			slog.Error("close interrupted runs", "workspace", workspace.WorkspaceID, "error", err)
		}
	}
}

func runRetention(ctx context.Context, server *api.Server) error {
	status, err := server.CleanupStorage(ctx)
	if err != nil {
		return err
	}
	if status.LastCleanupRemovedRuns != 0 {
		slog.Info("storage retention cleanup", "removedRuns", status.LastCleanupRemovedRuns, "freedBytes", status.LastCleanupFreedBytes, "totalBytes", status.TotalBytes)
	}
	return nil
}

// serveRetention evaluates the Engine-local run artifact policy at startup and
// then hourly. It is the engine's own periodic maintenance loop, never an RPC
// side effect.
func serveRetention(ctx context.Context, server *api.Server) {
	if err := runRetention(ctx, server); err != nil {
		slog.Error("storage retention cleanup failed", "error", err)
	}
	tick := time.NewTicker(retentionTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := runRetention(ctx, server); err != nil {
				slog.Error("storage retention cleanup failed", "error", err)
			}
		}
	}
}
