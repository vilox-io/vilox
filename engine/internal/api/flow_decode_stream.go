package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/flowdecode"
)

func (s *Server) decodeNetworkStream(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.DecodeStreams == nil {
		return nil, errors.New("NETWORK_STREAM_DECODER_UNAVAILABLE")
	}
	x := r.Params
	switch r.Method {
	case "network.decodeStream.open":
		return s.DecodeStreams.Open(ctx, r.WorkspaceID, p, flowdecode.StreamOpenRequest{FlowID: str(x, "flowId"), PluginID: str(x, "pluginId"), PluginVersion: str(x, "pluginVersion"), DecoderID: str(x, "decoderId"), ContextID: str(x, "contextId")})
	case "network.decodeStream.read":
		page, release, err := s.DecodeStreams.Read(ctx, r.WorkspaceID, p, flowdecode.StreamReadRequest{SessionID: str(x, "sessionId"), Cursor: str(x, "cursor"), Limit: networkPageLimit(x), Wait: boolean(x, "wait")})
		if err != nil {
			return nil, err
		}
		return ownedResponse{value: page, release: release}, nil
	case "network.decodeStream.close":
		id := str(x, "sessionId")
		err := s.DecodeStreams.CloseSession(ctx, r.WorkspaceID, p, id)
		return contracts.NetworkDecoderStreamCloseResult{SessionID: id, Closed: err == nil}, err
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
