package api

import (
	"context"
	"errors"
	"os"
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
	cases, err := s.Orchestrator.DiscoverCases(ctx, workspaceID, "", true)
	if err != nil {
		return err
	}
	for _, item := range cases {
		if item.Path != file {
			continue
		}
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
	if fromStep >= 0 {
		if file == "" {
			return nil, errors.New("RECORDING_CASE_REQUIRED")
		}
		view, err := s.Orchestrator.ReadCase(ctx, r.WorkspaceID, file)
		if err != nil {
			return nil, err
		}
		if !view.Editable {
			return nil, errors.New("CASE_NOT_LINEAR")
		}
		if fromStep >= len(view.Steps) {
			return nil, errors.New("RECORDING_FROM_STEP_INVALID")
		}
	}
	session, prefixCtx, err := recording.Default.Start(r.WorkspaceID, deviceID, file, appID, fromStep)
	if err != nil {
		return nil, err
	}
	if fromStep >= 0 {
		workspaceID := r.WorkspaceID
		recordingID := session.RecordingID
		go func() {
			err := prefixCtx.Err()
			if err == nil {
				err = s.Orchestrator.ExecuteRecordingPrefix(prefixCtx, workspaceID, file, deviceID, session.AppID, fromStep)
			}
			recording.Default.FinishPreparation(workspaceID, recordingID, err)
		}()
	}
	return map[string]any{"recordingId": session.RecordingID, "state": session.State}, nil
}

func (s *Server) caseRecordStop(ctx context.Context, r contracts.APIRequest) (any, error) {
	recordingID := str(r.Params, "recordingId")
	session, err := recording.Default.Stop(r.WorkspaceID, recordingID)
	if err != nil {
		return nil, err
	}
	specificApp := session.AppID != ""
	fallback := path.Join("cases", "recorded-"+strings.TrimPrefix(session.RecordingID, "recording-")+".vilox.ts")
	file := session.Path
	if file == "" {
		var packages []string
		if specificApp {
			workspace, err := s.workspace(ctx, r.WorkspaceID)
			if err != nil {
				return nil, err
			}
			targets, found := workspaceApplicationTargets(workspace, session.AppID)
			if !found {
				return nil, errors.New("APPLICATION_NOT_FOUND")
			}
			for _, target := range targets {
				packages = append(packages, target)
			}
		}
		source, err := recording.ApplicationSource(strings.TrimSuffix(path.Base(fallback), ".vilox.ts"), session.AppID, session.Steps, packages...)
		if err != nil {
			return nil, err
		}
		view, err := s.Orchestrator.SaveCase(ctx, r.WorkspaceID, fallback, &source, nil, true)
		if err != nil {
			return nil, err
		}
		return recordedCase(view, session.Skipped), nil
	}
	steps := append([]recording.Step{}, session.Steps...)
	if session.FromStep >= 0 {
		existing, readErr := s.Orchestrator.ReadCase(ctx, r.WorkspaceID, file)
		if readErr == nil {
			if !existing.Editable {
				if specificApp {
					return nil, errors.New("CASE_NOT_LINEAR")
				}
				return s.saveRecordedCase(ctx, r.WorkspaceID, fallback, steps, session.Skipped)
			}
			at := session.FromStep + 1
			if at > len(existing.Steps) {
				at = len(existing.Steps)
			}
			merged := make([]recording.Step, 0, len(existing.Steps)+len(steps))
			merged = append(merged, existing.Steps[:at]...)
			merged = append(merged, steps...)
			merged = append(merged, existing.Steps[at:]...)
			steps = merged
		} else if !errors.Is(readErr, os.ErrNotExist) {
			if specificApp {
				return nil, readErr
			}
			return s.saveRecordedCase(ctx, r.WorkspaceID, fallback, steps, session.Skipped)
		}
	}
	view, err := s.Orchestrator.SaveCase(ctx, r.WorkspaceID, file, nil, steps, false)
	if err != nil {
		if file == fallback || specificApp {
			return nil, err
		}
		return s.saveRecordedCase(ctx, r.WorkspaceID, fallback, steps, session.Skipped)
	}
	return recordedCase(view, session.Skipped), nil
}

func (s *Server) saveRecordedCase(ctx context.Context, workspace, file string, steps []recording.Step, skipped []recording.Skip) (any, error) {
	view, err := s.Orchestrator.SaveCase(ctx, workspace, file, nil, steps, false)
	if err != nil {
		return nil, err
	}
	return recordedCase(view, skipped), nil
}

func recordedCase(view orchestrator.CaseView, skipped []recording.Skip) map[string]any {
	if skipped == nil {
		skipped = []recording.Skip{}
	}
	return map[string]any{"path": view.Path, "source": view.Source, "skipped": skipped}
}
