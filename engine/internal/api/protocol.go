package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) protocolOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Protocol == nil {
		return nil, errors.New("PROTOCOL_SOURCE_MANAGER_UNAVAILABLE")
	}
	switch r.Method {
	case "protocol.sources.list":
		return s.Protocol.List()
	case "protocol.source.update":
		return s.Protocol.Update(ctx, str(r.Params, "sourceId"), str(r.Params, "branch"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
