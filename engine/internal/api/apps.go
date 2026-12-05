package api

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/recording"
)

func (s *Server) appOperation(ctx context.Context, _ authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	action := strings.TrimPrefix(r.Method, "app.")
	switch action {
	case "list":
		return s.Authority.ListApps(ctx, str(x, "deviceId"))
	case "install":
		return s.Authority.RunApp(ctx, str(x, "deviceId"), "install", str(x, "appId"), str(x, "path"))
	case "uninstall":
		return s.Authority.RunApp(ctx, str(x, "deviceId"), "uninstall", str(x, "appId"), "")
	case "launch":
		result, err := s.Authority.RunApp(ctx, str(x, "deviceId"), "launch", str(x, "appId"), "")
		if err == nil {
			recording.Default.Capture(r.WorkspaceID, str(x, "deviceId"), "launch", x)
		}
		return result, err
	case "stop", "terminate":
		result, err := s.Authority.RunApp(ctx, str(x, "deviceId"), "stop", str(x, "appId"), "")
		if err == nil {
			recording.Default.Capture(r.WorkspaceID, str(x, "deviceId"), "terminate", x)
		}
		return result, err
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
