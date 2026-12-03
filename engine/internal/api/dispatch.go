package api

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
)

func (s *Server) dispatch(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	ctx = executiontrace.Request(ctx, r.RequestID)
	defer executiontrace.Stage(ctx, "api."+r.Method)()
	domain, _, _ := strings.Cut(r.Method, ".")
	switch domain {
	case "plugin":
		return s.pluginOperation(ctx, r)
	case "debug":
		return s.debugOperation(ctx, p, r)
	case "recording":
		return s.recordingOperation(ctx, p, r)
	case "ai":
		return s.testOperation(ctx, p, r)
	case "engine":
		return s.runtimeOperation(ctx, r)
	case "request", "auth", "studio":
		return s.systemOperation(ctx, p, r)
	case "workspace", "policy":
		return s.workspaceOperation(ctx, p, r)
	case "device", "media", "manual", "input":
		return s.deviceOperation(ctx, p, r)
	case "coverage":
		return s.coverageOperation(ctx, r)
	case "case", "verification", "run", "attempt", "model", "explore", "goal":
		return s.testOperation(ctx, p, r)
	case "network":
		return s.networkOperation(ctx, p, r)
	case "protocol":
		return s.protocolOperation(ctx, r)
	case "mock":
		return s.mockOperation(ctx, r.WorkspaceID, r.Method, r.Params)
	case "report", "evidence", "baseline":
		return s.evidenceOperation(ctx, p, r)
	case "repro":
		return s.reproOperation(ctx, r)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
