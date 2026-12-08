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

func defaultRetentionSettings() rundir.RetentionSettings {
	return rundir.RetentionSettings{RetentionDays: defaultStorageRetentionDays, MaxBytes: defaultStorageMaxBytes}
}

func validateStorageSettings(settings rundir.RetentionSettings) error {
	if settings.RetentionDays < 1 || settings.RetentionDays > 3650 {
		return errors.New("STORAGE_RETENTION_DAYS_INVALID")
	}
	if settings.MaxBytes < 1<<20 {
		return errors.New("STORAGE_MAX_BYTES_INVALID")
	}
	return nil
}

func (s *Server) storageSettings(ctx context.Context) (rundir.RetentionSettings, error) {
	settings := defaultRetentionSettings()
	var stored rundir.RetentionSettings
	_, err := s.Store.Get(ctx, storageSettingsKind, storageSettingsID, &stored)
	if errors.Is(err, store.ErrNotFound) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if stored.RetentionDays != 0 {
		settings.RetentionDays = stored.RetentionDays
	}
	if stored.MaxBytes != 0 {
		settings.MaxBytes = stored.MaxBytes
	}
	settings.UpdatedAt = stored.UpdatedAt
	return settings, validateStorageSettings(settings)
}

func (s *Server) storageWorkspaces(ctx context.Context) ([]rundir.WorkspaceRef, error) {
	rows, err := s.Store.List(ctx, "workspace", "")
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

func (s *Server) storageCleanupState(ctx context.Context) (storageCleanupState, error) {
	var state storageCleanupState
	_, err := s.Store.Get(ctx, storageCleanupKind, storageCleanupID, &state)
	if errors.Is(err, store.ErrNotFound) {
		return storageCleanupState{}, nil
	}
	return state, err
}

func (s *Server) evaluateStorage(ctx context.Context, apply bool) (contracts.StorageStatus, error) {
	settings, err := s.storageSettings(ctx)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	workspaces, err := s.storageWorkspaces(ctx)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	report, err := rundir.EvaluateRetention(workspaces, settings, time.Now().UTC(), apply)
	if err != nil {
		return contracts.StorageStatus{}, err
	}
	state := storageCleanupState{}
	if apply {
		state = storageCleanupState{At: report.EvaluatedAt, RemovedRuns: report.RemovedRuns, FreedBytes: report.FreedBytes}
		if err = s.Store.Put(ctx, storageCleanupKind, storageCleanupID, "", state); err != nil {
			return contracts.StorageStatus{}, err
		}
	} else {
		state, err = s.storageCleanupState(ctx)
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
		settings, err := s.storageSettings(ctx)
		if err != nil {
			return nil, err
		}
		if raw := r.Params["retentionDays"]; raw != nil {
			value, err := decodeParams[int64](raw)
			if err != nil {
				return nil, err
			}
			settings.RetentionDays = value
		}
		if raw := r.Params["maxBytes"]; raw != nil {
			value, err := decodeParams[int64](raw)
			if err != nil {
				return nil, err
			}
			settings.MaxBytes = value
		}
		if err = validateStorageSettings(settings); err != nil {
			return nil, err
		}
		settings.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		s.mutation.Lock()
		defer s.mutation.Unlock()
		if err = s.Store.Put(ctx, storageSettingsKind, storageSettingsID, "", settings); err != nil {
			return nil, err
		}
		return s.evaluateStorage(ctx, false)
	case "engine.storageCleanup":
		s.mutation.Lock()
		defer s.mutation.Unlock()
		return s.evaluateStorage(ctx, true)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
