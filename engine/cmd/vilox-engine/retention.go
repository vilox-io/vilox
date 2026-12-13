package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const retentionTick = time.Hour

func retentionSettings(ctx context.Context, db *store.Store) rundir.RetentionSettings {
	settings := rundir.RetentionSettings{RetentionDays: 7, MaxBytes: 10 << 30}
	var stored rundir.RetentionSettings
	if _, err := db.Get(ctx, "storage_settings", "engine", &stored); err == nil {
		if stored.RetentionDays != 0 {
			settings.RetentionDays = stored.RetentionDays
		}
		if stored.MaxBytes != 0 {
			settings.MaxBytes = stored.MaxBytes
		}
	}
	return settings
}

func retentionWorkspaces(ctx context.Context, db *store.Store) ([]rundir.WorkspaceRef, error) {
	rows, err := db.List(ctx, "workspace", "")
	if err != nil {
		return nil, err
	}
	workspaces := make([]rundir.WorkspaceRef, 0, len(rows))
	for _, raw := range rows {
		var workspace contracts.Workspace
		if err = contracts.DecodeJSON(raw, &workspace); err != nil {
			return nil, err
		}
		workspaces = append(workspaces, rundir.WorkspaceRef{WorkspaceID: workspace.WorkspaceID, Name: workspace.Name, Root: workspace.Root})
	}
	return workspaces, nil
}

func interruptAbandonedRuns(ctx context.Context, db *store.Store) {
	workspaces, err := retentionWorkspaces(ctx, db)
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

func runRetention(ctx context.Context, db *store.Store) error {
	workspaces, err := retentionWorkspaces(ctx, db)
	if err != nil {
		return err
	}
	report, err := rundir.EvaluateRetention(workspaces, retentionSettings(ctx, db), time.Now().UTC(), true)
	if err != nil {
		return err
	}
	state := map[string]any{"at": report.EvaluatedAt, "removedRuns": report.RemovedRuns, "freedBytes": report.FreedBytes}
	if err = db.Put(ctx, "storage_cleanup_state", "engine", "", state); err != nil {
		return err
	}
	if report.RemovedRuns != 0 {
		slog.Info("storage retention cleanup", "removedRuns", report.RemovedRuns, "freedBytes", report.FreedBytes, "totalBytes", report.TotalBytes)
	}
	return nil
}

// serveRetention evaluates the Engine-local run artifact policy at startup and
// then hourly. It is the engine's own periodic maintenance loop, never an RPC
// side effect.
func serveRetention(ctx context.Context, db *store.Store) {
	if err := runRetention(ctx, db); err != nil {
		slog.Error("storage retention cleanup failed", "error", err)
	}
	tick := time.NewTicker(retentionTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := runRetention(ctx, db); err != nil {
				slog.Error("storage retention cleanup failed", "error", err)
			}
		}
	}
}
