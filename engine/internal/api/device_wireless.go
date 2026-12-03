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
		result, err := s.Authority.ConnectWirelessDebug(ctx, r.RequestID, str(r.Params, "platform"), str(r.Params, "target"))
		if err != nil {
			return result, err
		}
		result.Device = s.withDeviceProxy(ctx, result.Device)
		return result, nil
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
