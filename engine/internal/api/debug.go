package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func (s *Server) debugOperation(ctx context.Context, _ authz.Principal, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "debug.status":
		return s.Orchestrator.DebugStatus(ctx, r.WorkspaceID, str(r.Params, "runId"))
	case "debug.resume":
		return s.Orchestrator.DebugResume(ctx, r.WorkspaceID, str(r.Params, "runId"), str(r.Params, "attemptId"), str(r.Params, "checkpointId"), str(r.Params, "mode"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
