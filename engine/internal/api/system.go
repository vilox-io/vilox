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
	case "studio.status":
		return map[string]any{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash, "state": "ready", "workspaceAuthority": "studio", "lanControl": false}, nil
	case "studio.snapshot":
		request, err := decodeParams[studioSnapshotRequest](x)
		if err != nil {
			return nil, err
		}
		return s.snapshot(ctx, p, ws, request)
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
