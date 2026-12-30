package api

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/recording"
)

func (s *Server) checkRecordingAttribution(ctx context.Context, workspaceID, file, appID string, additional bool) error {
	if file == "" {
		return nil
	}
	cases, err := s.Orchestrator.FindCases(ctx, []string{workspaceID}, orchestrator.CaseQuery{Path: file, Collect: true})
	if err != nil {
		return err
	}
	for _, item := range cases {
		if item.AppID == appID {
			return nil
		}
		return errors.New("RECORDING_APP_OWNERSHIP_UNSUPPORTED")
	}
	if !additional {
		return nil
	}
	return errors.New("RECORDING_APP_OWNERSHIP_UNSUPPORTED")
}

func (s *Server) caseRecordStart(ctx context.Context, r contracts.APIRequest) (any, error) {
	fromStep := -1
	if value, exists := r.Params["fromStep"]; exists {
		decoded, err := decodeParams[int](value)
		if err != nil {
			return nil, err
		}
		fromStep = decoded
	}
	deviceID := str(r.Params, "deviceId")
	file := str(r.Params, "path")
	appID := strings.TrimSpace(str(r.Params, "appId"))
	additionalApp := false
	if file != "" || appID != "" {
		w, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if file != "" {
			file, err = orchestrator.NormalizeCasePath(w.Root, file)
			if err != nil {
				return nil, err
			}
		}
		if appID != "" && appID != w.AppID {
			found := false
			for _, application := range w.Applications {
				if application.ID == appID {
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("APPLICATION_NOT_FOUND")
			}
			additionalApp = true
		}
	}
	if appID != "" {
		if err := s.checkRecordingAttribution(ctx, r.WorkspaceID, file, appID, additionalApp); err != nil {
			return nil, err
		}
	}
	if s.Authority != nil {
		recording.Default.SetEmit(s.Authority.Emit)
	}
	target := recording.Target{Path: file, FromStep: fromStep, Version: str(r.Params, "expectedVersion")}
	createOnly := boolean(r.Params, "createOnly")
	if target.Version != "" && createOnly {
		return nil, errors.New("CASE_WRITE_CONDITIONS_EXCLUSIVE")
	}
	if file == "" && (fromStep >= 0 || target.Version != "") || createOnly && fromStep >= 0 {
		return nil, errors.New("RECORDING_CASE_REQUIRED")
	}
	var prefix string
	if file != "" && !createOnly {
		if target.Version == "" {
			return nil, errors.New("CASE_VERSION_REQUIRED")
		}
		var err error
		prefix, err = s.Orchestrator.PrepareRecording(ctx, r.WorkspaceID, &target)
		if err != nil {
			return nil, err
		}
	}
	session, prefixCtx, err := recording.Default.Start(r.WorkspaceID, deviceID, appID, target)
	if err != nil {
		return nil, err
	}
	if fromStep >= 0 {
		workspaceID := r.WorkspaceID
		recordingID := session.RecordingID
		go func() {
			err := prefixCtx.Err()
			if err == nil {
				err = s.Orchestrator.ExecuteRecordingPrefix(prefixCtx, session, prefix)
			}
			recording.Default.FinishPreparation(workspaceID, recordingID, err)
		}()
	}
	return map[string]any{"recordingId": session.RecordingID, "state": session.State}, nil
}

// The recorder has already released the device when saving fails. Tell Studio
// to drop that session even on a version conflict or diagnostic error.
type recordingSaveError struct{ error }

func (e recordingSaveError) Unwrap() error { return e.error }
func (e recordingSaveError) OutcomeData() any {
	return map[string]any{"recordingStopped": true}
}

func (s *Server) caseRecordStop(ctx context.Context, r contracts.APIRequest) (any, error) {
	recordingID := str(r.Params, "recordingId")
	session, err := recording.Default.Stop(r.WorkspaceID, recordingID)
	if err != nil {
		return nil, err
	}
	if boolean(r.Params, "discard") || session.State != recording.StateRecording || len(session.Steps) == 0 {
		return map[string]any{"saved": false, "path": session.Path, "source": session.Source, "skipped": session.Skipped}, nil
	}
	view, err := s.saveRecording(ctx, session)
	if err != nil {
		return nil, recordingSaveError{err}
	}
	return map[string]any{"saved": true, "path": view.Path, "source": view.Source, "skipped": session.Skipped}, nil
}

func (s *Server) saveRecording(ctx context.Context, session recording.Session) (orchestrator.CaseView, error) {
	file := session.Path
	edit := orchestrator.CaseWrite{
		Recording: true, FromStep: session.FromStep, ExpectedVersion: session.Version, Steps: session.Steps,
	}
	if session.Version == "" {
		if file == "" {
			file = path.Join("cases", "recorded-"+strings.TrimPrefix(session.RecordingID, "recording-")+".vilox.ts")
		}
		var packages []string
		if session.AppID != "" {
			workspace, err := s.workspace(ctx, session.WorkspaceID)
			if err != nil {
				return orchestrator.CaseView{}, err
			}
			targets, found := workspaceApplicationTargets(workspace, session.AppID)
			if !found {
				return orchestrator.CaseView{}, errors.New("APPLICATION_NOT_FOUND")
			}
			for _, target := range targets {
				packages = append(packages, target)
			}
		}
		source, err := recording.ApplicationSource(strings.TrimSuffix(path.Base(file), ".vilox.ts"), session.AppID, session.Steps, packages...)
		if err != nil {
			return orchestrator.CaseView{}, err
		}
		edit = orchestrator.CaseWrite{Recording: true, CreateOnly: true, Source: &source}
	}
	return s.Orchestrator.SaveCase(ctx, session.WorkspaceID, file, edit)
}
