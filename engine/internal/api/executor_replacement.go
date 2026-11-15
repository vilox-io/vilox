package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (s *Server) executorReplacementOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.Authority == nil {
		return nil, errors.New("DEVICE_AUTHORITY_UNAVAILABLE")
	}
	id := str(r.Params, "replacementId")
	switch r.Method {
	case "device.executorReplacement.plan":
		return s.Authority.PlanExecutorReplacement(ctx, r.WorkspaceID, p.ID, id, str(r.Params, "deviceId"), str(r.Params, "preparationId"), str(r.Params, "artifact"), str(r.Params, "testArtifact"))
	case "device.executorReplacement.execute":
		return s.Authority.ExecuteExecutorReplacement(ctx, r.WorkspaceID, p.ID, id)
	case "device.executorReplacement.get":
		return s.Authority.ExecutorReplacement(ctx, r.WorkspaceID, p.ID, id)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
