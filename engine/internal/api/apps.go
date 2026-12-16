package api

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/recording"
)

func (s *Server) appOperation(ctx context.Context, _ authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	action := strings.TrimPrefix(r.Method, "app.")
	switch action {
	case "list":
		return s.Authority.ListApps(ctx, str(x, "deviceId"))
	case "install":
		path := str(x, "path")
		if path != "" && !filepath.IsAbs(path) {
			w, err := s.workspace(ctx, r.WorkspaceID)
			if err != nil {
				return nil, err
			}
			clean := filepath.Clean(path)
			if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
				return nil, errors.New("APP_ARTIFACT_PATH_INVALID")
			}
			path = filepath.Join(w.Root, clean)
		}
		return s.Authority.RunApp(ctx, str(x, "deviceId"), "install", str(x, "appId"), path)
	case "uninstall":
		return s.Authority.RunApp(ctx, str(x, "deviceId"), "uninstall", str(x, "appId"), "")
	case "launch":
		var arguments map[string]string
		if x["arguments"] != nil {
			var err error
			arguments, err = decodeParams[map[string]string](x["arguments"])
			if err != nil {
				return nil, err
			}
		}
		result, err := s.Authority.LaunchApp(ctx, str(x, "deviceId"), str(x, "appId"), authority.AppLaunch{
			Arguments:   arguments,
			AbilityName: str(x, "abilityName"),
		})
		if err == nil {
			if agentloop.SensitiveLaunchParams(x) {
				recording.Default.Skip(r.WorkspaceID, str(x, "deviceId"), "launch", "RECORDING_SENSITIVE_INPUT")
			} else {
				recording.Default.Capture(r.WorkspaceID, str(x, "deviceId"), "launch", x)
			}
		}
		return result, err
	case "stop":
		result, err := s.Authority.RunApp(ctx, str(x, "deviceId"), "stop", str(x, "appId"), "")
		if err == nil {
			recording.Default.Capture(r.WorkspaceID, str(x, "deviceId"), "terminate", x)
		}
		return result, err
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
