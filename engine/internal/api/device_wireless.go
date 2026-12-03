package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

func wirelessConnectSelection(params map[string]any) (target, device string, err error) {
	if target = str(params, "target"); target != "" {
		return target, "", nil
	}
	if device = str(params, "deviceId"); device == "" {
		return "", "", errors.New("WIRELESS_DEVICE_REQUIRED")
	}
	return "", device, nil
}

func (s *Server) wirelessDebugOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "device.wireless.discover":
		return s.Authority.DiscoverWireless(ctx, str(r.Params, "platform"))
	case "device.wireless.pair":
		return s.Authority.PairWireless(ctx, r.RequestID, str(r.Params, "platform"), str(r.Params, "target"), str(r.Params, "pairCode"))
	case "device.wireless.connect":
		target, deviceID, err := wirelessConnectSelection(r.Params)
		if err != nil {
			return nil, err
		}
		if target == "" {
			device, err := s.Authority.ConnectWireless(ctx, r.WorkspaceID, deviceID)
			if err != nil {
				return device, err
			}
			return contracts.WirelessConnectResult{
				Platform:  device.Platform,
				Stage:     "debug_connected",
				Target:    device.DebugTarget,
				Device:    s.withDeviceProxy(ctx, device),
				Transport: "network",
				CheckedAt: store.Now(),
			}, nil
		}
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
