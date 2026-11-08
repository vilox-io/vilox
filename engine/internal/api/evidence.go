package api

import (
	"context"
	"encoding/base64"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func (s *Server) evidenceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "report.open":
		report, err := s.Orchestrator.Report(ctx, ws, str(x, "runId"))
		if err != nil {
			return nil, err
		}
		return s.Evidence.OpenView(ctx, ws, p.ID, str(x, "runId"), report)
	case "report.renew", "report.close":
		return s.Evidence.RenewView(ctx, ws, p.ID, str(x, "leaseId"), r.Method == "report.close")
	case "report.get":
		return s.Orchestrator.Report(ctx, ws, str(x, "runId"))
	case "report.export":
		report, e := s.Orchestrator.Report(ctx, ws, str(x, "runId"))
		if e != nil {
			return nil, &evidence.ExportFailure{Receipt: contracts.ExportFailureReceipt{RunID: str(x, "runId"), Retired: true}, Cause: e}
		}
		return s.Evidence.ExportDownload(ctx, ws, str(x, "runId"), p.ID, report)
	case "report.exportRead":
		offset, valid := contracts.JSONInteger(x["offset"])
		if !valid {
			return nil, errors.New("REPORT_EXPORT_OFFSET_INVALID")
		}
		chunk, release, err := s.Evidence.ReadArchive(ctx, ws, p.ID, str(x, "archiveId"), offset)
		if err != nil {
			return nil, err
		}
		return ownedResponse{value: chunk, release: release}, nil
	case "report.exportClose":
		return map[string]any{"closed": true}, s.Evidence.CloseArchive(ctx, ws, p.ID, str(x, "archiveId"))
	case "report.brief":
		path, e := s.Orchestrator.Brief(ctx, ws, str(x, "runId"), str(x, "attemptId"))
		return map[string]any{"path": path}, e
	case "evidence.read":
		b, item, release, e := s.Evidence.ReadOwned(ctx, str(x, "evidenceId"), ws)
		if e != nil {
			return nil, e
		}
		return ownedResponse{value: map[string]any{"item": item, "base64": base64.StdEncoding.EncodeToString(b)}, release: release}, nil
	case "baseline.export", "baseline.import":
		return s.baselineAssetOperation(ctx, p, r)
	case "baseline.accept":
		item := str(x, "evidenceId")
		_, metadata, release, e := s.Evidence.ReadOwned(ctx, item, ws)
		if e != nil {
			return nil, e
		}
		defer release()
		if metadata.Kind != "screenshot" {
			return nil, errors.New("SCREENSHOT_REQUIRED")
		}
		record := map[string]any{"baselineId": store.ID("baseline"), "workspaceId": ws, "name": str(x, "name"), "evidenceId": item, "hash": metadata.Hash, "acceptedBy": p.ID, "acceptedAt": store.Now()}
		return record, s.Store.Put(ctx, "baseline", ws+":"+str(x, "name"), ws, record)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
