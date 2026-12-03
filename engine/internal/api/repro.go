package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) reproOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "repro.export":
		return s.Orchestrator.ExportRepro(ctx, r.WorkspaceID, str(r.Params, "runId"), str(r.Params, "attemptId"))
	case "repro.import":
		return s.Orchestrator.ImportRepro(ctx, r.WorkspaceID, str(r.Params, "path"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
