package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (s *Server) testOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	attempt := 0
	if value, ok := x["attempt"]; ok && r.Method == "run.triage" {
		n, err := decodeParams[int](value)
		if err != nil || n < 1 {
			return nil, errors.New("RUN_ATTEMPT_INVALID")
		}
		attempt = n
	}
	switch r.Method {
	case "run.reviews":
		frame, err := decodeParams[contracts.RunReviewFrame](x["frame"])
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.StepReviews(ctx, ws, frame)
	case "run.review":
		request, err := decodeParams[contracts.RunReviewRequest](x)
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.ReviewRun(ctx, ws, request)
	case "run.quality":
		limit := 30
		if value, ok := x["limit"]; ok {
			decoded, err := decodeParams[int](value)
			if err != nil || decoded < 1 || decoded > 100 {
				return nil, errors.New("RUN_QUALITY_LIMIT_INVALID")
			}
			limit = decoded
		}
		return s.Orchestrator.RunQuality(ctx, ws, limit)
	case "run.impact":
		return s.Orchestrator.ImpactFileRun(ctx, ws, str(x, "runId"), boolean(x, "includeWorkspace"))
	case "run.diagnose":
		return s.Orchestrator.DiagnoseFileRun(ctx, ws, str(x, "runId"))
	case "run.triage":
		return s.Orchestrator.TriageFileRun(ctx, ws, str(x, "runId"), str(x, "cellId"), attempt, str(x, "compareRunId"))
	case "case.list":
		return s.listCases(ctx, []string{ws}, r.Params)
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
		edit := orchestrator.CaseWrite{
			Source: source, Steps: steps, CreateOnly: boolean(x, "createOnly"), ExpectedVersion: str(x, "expectedVersion"),
		}
		if request, ok := x["draftRequest"].(map[string]any); ok {
			if source == nil || steps != nil || !edit.CreateOnly {
				return nil, errors.New("CASE_DRAFT_NEW_SOURCE_REQUIRED")
			}
			draft, err := (&agentloop.Service{Store: s.Store}).Draft(ctx, ws, request)
			if err != nil {
				return nil, err
			}
			provenance, err := decodeParams[contracts.AgentDraftProvenance](draft["provenance"])
			if err != nil {
				return nil, err
			}
			edit.Origin = &contracts.CaseDraftOrigin{Provenance: provenance, Edited: draft["source"] != *source}
		}
		return s.Orchestrator.SaveCase(ctx, ws, str(x, "path"), edit)
	case "case.delete":
		if err := s.Orchestrator.DeleteCase(ctx, ws, str(x, "path"), str(x, "expectedVersion")); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "case.check":
		return s.Orchestrator.CheckCase(ctx, ws, str(x, "path"), str(x, "project"))
	case "case.qualify":
		runID, err := s.Orchestrator.QualifyCase(ctx, ws, str(x, "path"), str(x, "appId"), stringsParam(x, "deviceIds"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"runId": runID}, nil
	case "case.reference":
		frame, err := decodeParams[contracts.RunReviewFrame](x["frame"])
		if err != nil {
			return nil, err
		}
		path, err := s.Orchestrator.UpdateReference(ctx, ws, frame, str(x, "expectedVersion"))
		if err != nil {
			return nil, err
		}
		return map[string]string{"path": path}, nil
	case "case.record.start":
		return s.caseRecordStart(ctx, r)
	case "case.record.get":
		id := str(x, "recordingId")
		state, failure, err := recording.Default.Status(ws, id)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"recordingId": id, "state": state}
		if failure != "" {
			result["error"] = failure
		}
		return result, nil
	case "case.record.stop":
		return s.caseRecordStop(ctx, r)
	case "run.preflight", "run.start":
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
		request := orchestrator.RunRequest{
			Cases: stringsParam(x, "cases"), Devices: stringsParam(x, "deviceIds"), Kind: str(x, "kind"),
			AppID: str(x, "appId"), Repeat: repeat, Order: str(x, "order"), Seed: seed, App: app, Scene: sceneParam(x["scene"]), Project: str(x, "project"),
			RequireDevicesIdle: boolean(x, "requireDevicesIdle"), ReferenceDeviceID: str(x, "referenceDeviceId"),
		}
		if value, exists := x["cells"]; exists {
			decoded, err := decodeRunCells(value)
			if err != nil {
				return nil, err
			}
			if len(decoded) == 0 {
				return nil, errors.New("RUN_CELLS_EMPTY")
			}
			for _, cell := range decoded {
				request.Cells = append(request.Cells, rundir.CellRef(cell))
			}
		}
		if r.Method == "run.preflight" {
			return s.Orchestrator.PreflightFiles(ctx, ws, request)
		}
		runID, err := s.Orchestrator.StartFiles(ctx, ws, request)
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
			if len(decoded) == 0 {
				return nil, errors.New("RUN_CELLS_EMPTY")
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
			if len(decoded) == 0 {
				return nil, errors.New("RUN_CELLS_EMPTY")
			}
			cells = decoded
		}
		deviceMap, err := decodeParams[map[string]string](x["deviceMap"])
		if err != nil {
			return nil, err
		}
		runID, err := s.Orchestrator.RerunFileRun(
			ctx, ws, str(x, "runId"), cells, str(x, "mode"), deviceMap, boolean(x, "remainingOnly"), agentloop.ToolSessionDeviceID(ctx),
		)
		if err != nil {
			return nil, err
		}
		return map[string]any{"runId": runID}, nil
	case "run.pause", "run.resume":
		return nil, s.Orchestrator.SetFileRunPaused(ctx, ws, str(x, "runId"), r.Method == "run.pause", agentloop.ToolSessionDeviceID(ctx))
	case "run.cancel":
		return nil, s.Orchestrator.CancelFileRun(ctx, ws, str(x, "runId"))
	case "attempt.op":
		return s.Orchestrator.Op(ctx, p, ws, str(x, "attemptId"), str(x, "operation"), object(x, "params"))
	case "model.get":
		return s.Model.Configuration(ctx, ws)
	case "model.probe":
		return s.Model.Probe(ctx, ws, str(x, "connectionId"))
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
	cells, err := decodeParams[[]orchestrator.RunCellRef](value)
	if err != nil {
		return nil, errors.New("RUN_CELLS_INVALID")
	}
	return cells, nil
}
