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
	if file != "" {
		w, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		file, err = orchestrator.NormalizeCasePath(w.Root, file)
		if err != nil {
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
	session, err := recording.Default.Start(r.WorkspaceID, deviceID, file, fromStep)
	if err != nil {
		return nil, err
	}
	if fromStep >= 0 {
		go func() {
			err := s.Orchestrator.ExecuteRecordingPrefix(context.Background(), r.WorkspaceID, file, deviceID, fromStep)
			recording.Default.FinishPreparation(r.WorkspaceID, session.RecordingID, err)
		}()
	}
	return map[string]any{"recordingId": session.RecordingID, "state": session.State}, nil
}

func (s *Server) caseRecordStop(ctx context.Context, r contracts.APIRequest) (any, error) {
	session, err := recording.Default.Stop(r.WorkspaceID, str(r.Params, "recordingId"))
	if err != nil {
		return nil, err
	}
	fallback := path.Join("cases", "recorded-"+strings.TrimPrefix(session.RecordingID, "recording-")+".vilox.ts")
	file := session.Path
	if file == "" {
		file = fallback
	}
	steps := append([]recording.Step{}, session.Steps...)
	if session.FromStep >= 0 {
		existing, readErr := s.Orchestrator.ReadCase(ctx, r.WorkspaceID, file)
		if readErr == nil {
			if !existing.Editable {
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
			return s.saveRecordedCase(ctx, r.WorkspaceID, fallback, steps, session.Skipped)
		}
	}
	view, err := s.Orchestrator.SaveCase(ctx, r.WorkspaceID, file, nil, steps, false)
	if err != nil {
		if file == fallback {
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
