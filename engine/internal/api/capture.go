package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) captureOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Net == nil {
		return nil, errors.New("NETPLANE_UNAVAILABLE")
	}
	if err := s.Net.RefreshWorkspace(ctx, r.WorkspaceID); err != nil {
		return nil, err
	}
	switch r.Method {
	case "capture.start", "capture.stop":
		deviceID := str(r.Params, "deviceId")
		if deviceID == "" {
			return nil, errors.New("DEVICE_ID_REQUIRED")
		}
		if r.Method == "capture.stop" {
			proxy := s.Net.DeviceProxy(deviceID)
			if err := s.Net.StopManualDevice(ctx, deviceID, r.WorkspaceID); err != nil {
				return nil, err
			}
			return map[string]any{"proxy": proxy}, nil
		}
		device, err := s.Authority.Device(ctx, deviceID)
		if err != nil {
			return nil, err
		}
		proxy, err := s.Net.EnsureManualDevice(ctx, device, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"proxy": proxy}, nil
	case "capture.flows":
		since, err := integerParam(r.Params, "sinceSeq")
		if err != nil {
			return nil, err
		}
		return s.Net.CaptureFlows(r.WorkspaceID, str(r.Params, "deviceId"), str(r.Params, "query"), since), nil
	case "capture.flow":
		return s.Net.Flow(r.WorkspaceID, str(r.Params, "flowId"))
	case "capture.ca":
		deviceID := str(r.Params, "deviceId")
		if deviceID == "" {
			return s.Net.CaptureCA(ctx, "")
		}
		device, err := s.Authority.Device(ctx, deviceID)
		if err != nil {
			return nil, err
		}
		return s.Net.CaptureCAForDevice(ctx, &device)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func integerParam(params map[string]any, key string) (int64, error) {
	if params[key] == nil {
		return 0, nil
	}
	value, ok := contracts.JSONInteger(params[key])
	if !ok {
		return 0, errors.New("INVALID_INTEGER_PARAM")
	}
	return value, nil
}
