package api

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	defaultStorageRetentionDays int64 = 7
	defaultStorageMaxBytes      int64 = 10 << 30
	storageSettingsKind               = "storage_settings"
	storageSettingsID                 = "engine"
	storageCleanupKind                = "storage_cleanup_state"
	storageCleanupID                  = "engine"
)

type storageCleanupState struct {
	At          string `json:"at"`
	RemovedRuns int64  `json:"removedRuns"`
	FreedBytes  int64  `json:"freedBytes"`
}

func storageSettings(ctx context.Context, db *store.Store) (rundir.RetentionSettings, error) {
	var values map[string]any
	_, err := db.Get(ctx, storageSettingsKind, storageSettingsID, &values)
	if errors.Is(err, store.ErrNotFound) {
		return rundir.RetentionSettings{RetentionDays: defaultStorageRetentionDays, MaxBytes: defaultStorageMaxBytes}, nil
	}
	if err != nil {
		return rundir.RetentionSettings{}, err
	}
	// Only a missing limit can use its default. An empty record, explicit
	// null or zero must never authorize deletion under a different policy.
	_, hasDays := values["retentionDays"]
	_, hasLimit := values["maxBytes"]
	if !hasDays && !hasLimit {
		return rundir.RetentionSettings{}, errors.New("STORAGE_RETENTION_DAYS_INVALID")
	}
	if !hasDays {
		values["retentionDays"] = defaultStorageRetentionDays
	}
	if !hasLimit {
		values["maxBytes"] = defaultStorageMaxBytes
	}
	settings, err := decodeParams[rundir.RetentionSettings](values)
	if err != nil {
		return rundir.RetentionSettings{}, err
	}
	return settings, settings.Validate()
}

// StorageWorkspaces lists the registered roots for retention and interrupted runs.
func StorageWorkspaces(ctx context.Context, db *store.Store) ([]rundir.WorkspaceRef, error) {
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

func storageStatus(settings rundir.RetentionSettings, report rundir.RetentionReport, state storageCleanupState) contracts.StorageStatus {
	workspaces := make([]contracts.StorageUsageWorkspace, 0, len(report.Usage))
	for _, usage := range report.Usage {
		workspaces = append(workspaces, contracts.StorageUsageWorkspace{
			WorkspaceID: usage.WorkspaceID,
			Name:        usage.Name,
			Root:        usage.Root,
			Bytes:       usage.Bytes,
			Runs:        usage.Runs,
		})
	}
	return contracts.StorageStatus{
		Settings: contracts.StorageSettings{
			RetentionDays: settings.RetentionDays,
			MaxBytes:      settings.MaxBytes,
			UpdatedAt:     settings.UpdatedAt,
		},
		TotalBytes:             report.TotalBytes,
		RunCount:               report.RunCount,
		Workspaces:             workspaces,
		LastCleanupAt:          state.At,
		LastCleanupRemovedRuns: state.RemovedRuns,
		LastCleanupFreedBytes:  state.FreedBytes,
	}
}

func readStorageCleanupState(ctx context.Context, db *store.Store) (storageCleanupState, error) {
	var state storageCleanupState
	_, err := db.Get(ctx, storageCleanupKind, storageCleanupID, &state)
	if errors.Is(err, store.ErrNotFound) {
		return storageCleanupState{}, nil
	}
	return state, err
}

// CleanupStorage serializes scheduled and manual deletion with policy changes.
// A saved limit must not be followed by a removal based on an older limit.
func (s *Server) CleanupStorage(ctx context.Context) (contracts.StorageStatus, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	return s.evaluateStorage(ctx, true)
}

func (s *Server) evaluateStorage(ctx context.Context, apply bool) (contracts.StorageStatus, error) {
	db := s.Store
	settings, err := storageSettings(ctx, db)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	workspaces, err := StorageWorkspaces(ctx, db)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	report, err := rundir.EvaluateRetention(ctx, workspaces, settings, time.Now().UTC(), apply)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	state := storageCleanupState{}
	if apply {
		state = storageCleanupState{At: report.EvaluatedAt, RemovedRuns: report.RemovedRuns, FreedBytes: report.FreedBytes}
		if err = db.Put(ctx, storageCleanupKind, storageCleanupID, "", state); err != nil {
			return contracts.StorageStatus{}, err
		}
	} else {
		state, err = readStorageCleanupState(ctx, db)
		if err != nil {
			return contracts.StorageStatus{}, err
		}
	}
	return storageStatus(settings, report, state), nil
}

func (s *Server) storageOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "engine.storageStatus":
		return s.evaluateStorage(ctx, false)
	case "engine.storageSet":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		settings, err := decodeParams[rundir.RetentionSettings](r.Params)
		if err != nil {
			return nil, err
		}
		// A complete replacement can repair a corrupt record. Partial edits
		// must read the previous policy successfully under the same lock.
		_, days := r.Params["retentionDays"]
		_, limit := r.Params["maxBytes"]
		if !days || !limit {
			current, err := storageSettings(ctx, s.Store)
			if err != nil {
				return nil, err
			}
			if !days {
				settings.RetentionDays = current.RetentionDays
			}
			if !limit {
				settings.MaxBytes = current.MaxBytes
			}
		}
		if err = settings.Validate(); err != nil {
			return nil, err
		}
		settings.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err = s.Store.Put(ctx, storageSettingsKind, storageSettingsID, "", settings); err != nil {
			return nil, err
		}
		return s.evaluateStorage(ctx, false)
	case "engine.storageCleanup":
		return s.CleanupStorage(ctx)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
