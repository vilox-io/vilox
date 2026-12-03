package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) assistOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if r.Method != "assist.plan" {
		return nil, errors.New("UNKNOWN_METHOD")
	}
	contextRunID := ""
	if current := object(r.Params, "context"); current != nil {
		contextRunID = str(current, "runId")
	}
	return s.Orchestrator.Plan(ctx, r.WorkspaceID, str(r.Params, "text"), contextRunID, s.Model)
}
