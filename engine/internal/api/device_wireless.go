package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (s *Server) wirelessDebugOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "device.wireless.discover":
		return s.Authority.DiscoverWireless(ctx, str(r.Params, "platform"))
	case "device.wireless.pair":
		return s.Authority.PairWireless(ctx, r.RequestID, str(r.Params, "platform"), str(r.Params, "target"), str(r.Params, "pairCode"))
	case "device.wireless.connect":
		return s.Authority.ConnectWirelessDebug(ctx, r.RequestID, str(r.Params, "platform"), str(r.Params, "target"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
