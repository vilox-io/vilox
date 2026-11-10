package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func (s *Server) systemOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "request.status":
		status, err := s.Store.RequestStatus(ctx, p.ID, ws, str(x, "method"), str(x, "requestId"))
		if err != nil {
			return nil, err
		}
		record := status.(map[string]any)

		return record, nil
	case "auth.closeMcp":
		return s.closeMCP(ctx, p)
	case "auth.delegateMcp":
		return s.Auth.DelegateMCP(ctx, p, ws)
	case "auth.delegateDevice":
		return s.Auth.DelegateDevice(ctx, p)
	case "auth.delegateProgram":
		return s.Auth.DelegateProgram(ctx, p, ws, stringsParam(x, "scopes"))
	case "auth.revokeProgram":
		return map[string]any{"revoked": true}, s.Auth.RevokeProgram(ctx, p, ws, str(x, "principalId"))
	case "studio.status":
		state := "ready"
		if s.Store.DispatchError() != nil {
			state = "durability_unavailable"
		}
		return map[string]any{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash, "state": state, "workspaceAuthority": "studio", "lanControl": false}, nil
	case "studio.snapshot":
		request, err := decodeParams[studioSnapshotRequest](x)
		if err != nil {
			return nil, err
		}
		return s.snapshot(ctx, p, ws, request)
	case "studio.resources.page":
		return s.studioResourcesPage(ctx, ws, x)
	case "studio.history.blockers":
		return s.studioHistoryBlockers(ctx, p, ws, x)
	case "studio.history.delete":
		return s.deleteInvalidStudioHistory(ctx, ws, x)
	case "studio.page":
		limit, err := decodeParams[int](x["limit"])
		if err != nil {
			return nil, err
		}
		return s.studioPage(ctx, ws, str(x, "collection"), str(x, "cursor"), limit)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
