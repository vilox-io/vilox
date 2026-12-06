package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/recording"
)

func (s *Server) testOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "run.triage":
		return s.Orchestrator.TriageFileRun(ctx, ws, str(x, "runId"), str(x, "cellId"))
	case "case.list":
		return s.Orchestrator.ListCases(ctx, ws)
	case "case.read":
		return s.Orchestrator.ReadCase(ctx, ws, str(x, "path"))
	case "case.save":
		var source *string
		if value, exists := x["source"]; exists {
			text, ok := value.(string)
			if !ok {
				return nil, errors.New("CASE_SOURCE_INVALID")
			}
			source = &text
		}
		var steps []recording.Step
		if value, exists := x["steps"]; exists {
			decoded, err := decodeParams[[]recording.Step](value)
			if err != nil {
				return nil, err
			}
			steps = decoded
		}
		return s.Orchestrator.SaveCase(ctx, ws, str(x, "path"), source, steps)
	case "case.delete":
		if err := s.Orchestrator.DeleteCase(ctx, ws, str(x, "path")); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "case.check":
		return s.Orchestrator.CheckCase(ctx, ws, str(x, "path"), str(x, "project"))
	case "case.qualify":
		runID, err := s.Orchestrator.QualifyCase(ctx, ws, str(x, "path"), stringsParam(x, "deviceIds"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"runId": runID}, nil
	case "case.baseline":
		step, err := decodeParams[int](x["step"])
		if err != nil {
			return nil, err
		}
		file, err := s.Orchestrator.SaveCaseBaseline(ctx, ws, str(x, "path"), str(x, "runId"), str(x, "cellId"), step)
		if err != nil {
			return nil, err
		}
		return map[string]any{"file": file}, nil
	case "case.record.start":
		return s.caseRecordStart(ctx, r)
	case "case.record.stop":
		return s.caseRecordStop(ctx, r)
	case "run.start":
		repeat := 0
		if value, exists := x["repeat"]; exists {
			decoded, err := decodeParams[int](value)
			if err != nil {
				return nil, err
			}
			repeat = decoded
		}
		var seed *int64
		if value, exists := x["seed"]; exists {
			decoded, err := decodeParams[int64](value)
			if err != nil {
				return nil, err
			}
			seed = &decoded
		}
		var app orchestrator.RunApp
		if value, exists := x["app"]; exists {
			decoded, err := decodeParams[orchestrator.RunApp](value)
			if err != nil {
				return nil, err
			}
			app = decoded
		}
		runID, err := s.Orchestrator.StartFiles(ctx, ws, orchestrator.RunRequest{
			Cases: stringsParam(x, "cases"), Devices: stringsParam(x, "deviceIds"), Kind: str(x, "kind"),
			Repeat: repeat, Order: str(x, "order"), Seed: seed, App: app, Scene: sceneParam(x["scene"]), Project: str(x, "project"),
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"runId": runID}, nil
	case "run.list":
		return s.Orchestrator.FileRuns(ctx, ws)
	case "run.get":
		return s.Orchestrator.FileRun(ctx, ws, str(x, "runId"))
	case "run.export":
		var cells []orchestrator.RunCellRef
		if value, exists := x["cells"]; exists {
			decoded, err := decodeRunCells(value)
			if err != nil {
				return nil, err
			}
			cells = decoded
		}
		file, err := s.Orchestrator.ExportFileRun(ctx, ws, str(x, "runId"), cells)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": file}, nil
	case "run.import":
		return s.Orchestrator.ImportFileRun(ctx, ws, str(x, "file"))
	case "run.rerun":
		var cells []orchestrator.RunCellRef
		if value, exists := x["cells"]; exists {
			decoded, err := decodeRunCells(value)
			if err != nil {
				return nil, err
			}
			cells = decoded
		}
		runID, err := s.Orchestrator.RerunFileRun(ctx, ws, str(x, "runId"), cells)
		if err != nil {
			return nil, err
		}
		return map[string]any{"runId": runID}, nil
	case "run.cancel":
		return nil, s.Orchestrator.CancelFileRun(ctx, ws, str(x, "runId"))
	case "run.step":
		return s.Orchestrator.RunStep(ctx, ws, str(x, "runId"), str(x, "action"))
	case "attempt.op":
		return s.Orchestrator.Op(ctx, p, ws, str(x, "attemptId"), str(x, "operation"), object(x, "params"))
	case "model.get":
		return s.Model.Configuration(ctx, ws)
	case "model.set":
		return s.Model.Set(ctx, ws, x)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func sceneParam(value any) map[string]any {
	if text, ok := value.(string); ok && text != "" {
		return map[string]any{"name": text}
	}
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return nil
}

func decodeRunCells(value any) ([]orchestrator.RunCellRef, error) {
	var cells []orchestrator.RunCellRef
	if err := json.Unmarshal(mustJSON(value), &cells); err == nil && len(cells) > 0 {
		return cells, nil
	}
	var ids []string
	if err := json.Unmarshal(mustJSON(value), &ids); err != nil {
		return nil, errors.New("RUN_CELLS_INVALID")
	}
	for _, id := range ids {
		index := strings.LastIndex(strings.TrimSuffix(id, "/"), "/")
		if index <= 0 || index == len(id)-1 {
			return nil, errors.New("RUN_CELL_ID_INVALID")
		}
		cells = append(cells, orchestrator.RunCellRef{CaseID: id[:index], DeviceID: id[index+1:]})
	}
	return cells, nil
}

func mustJSON(value any) []byte {
	raw, _ := json.Marshal(value)
	return raw
}
