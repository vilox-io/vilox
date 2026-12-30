package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/recording"
)

func (s *Server) deviceOperation(ctx context.Context, _ authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	switch r.Method {
	case "device.list":
		return s.Authority.Devices(ctx)
	case "device.discover":
		return s.Authority.DiscoverWirelessDevices(ctx, str(x, "platform"))
	case "device.prepare":
		_, err := s.Authority.PrepareDevice(ctx, str(x, "deviceId"), providers.Preparation{
			WorkspaceID:  r.WorkspaceID,
			Artifact:     str(x, "artifact"),
			TestArtifact: str(x, "testArtifact"),
			TeamID:       str(x, "teamId"),
			Transport:    str(x, "transport"),
		})
		if err != nil {
			return map[string]any{"ok": false, "reason": err.Error()}, nil
		}
		return map[string]any{"ok": true}, nil
	case "device.connect":
		return s.Authority.ConnectDevice(ctx, str(x, "platform"), str(x, "address"), str(x, "pairingAddress"), str(x, "pairingCode"))
	case "device.rename":
		return s.Authority.RenameDevice(ctx, str(x, "deviceId"), str(x, "name"))
	case "device.observe":
		projection := contracts.ObservationProjection(str(x, "projection"))
		if projection == "" {
			projection = contracts.ObservePixels
		}
		observation, err := s.Authority.ObserveProjection(ctx, str(x, "deviceId"), projection, nil)
		if err != nil {
			return nil, err
		}
		result := map[string]any{
			"appId":      observation.AppID,
			"source":     observation.Source,
			"stale":      observation.Stale,
			"capturedAt": observation.CapturedAt,
		}
		if contracts.ObservationHasPixels(projection) && len(observation.Screenshot) > 0 {
			result["screenshot"] = base64.StdEncoding.EncodeToString(observation.Screenshot)
		}
		if contracts.ObservationHasTree(projection) && observation.Tree != nil {
			result["tree"] = observation.Tree
			if observation.TreeComplete != nil {
				result["treeComplete"] = *observation.TreeComplete
			}
			if size := observation.Viewport["physicalSize"]; size != nil {
				result["physicalSize"] = size
			}
		}
		if observation.ObservationID != "" {
			result["observationId"] = observation.ObservationID
		}
		if observation.RunID != "" {
			result["runId"] = observation.RunID
		}
		if observation.CasePath != "" {
			result["casePath"] = observation.CasePath
		}
		if observation.CaseID != "" {
			result["caseId"] = observation.CaseID
		}
		return result, nil
	case "device.act":
		result, recordingParams, err := s.deviceAct(ctx, x)
		if err == nil && str(x, "action") == "type" && boolean(x, "sensitive") {
			recording.Default.Skip(r.WorkspaceID, str(x, "deviceId"), "type", "RECORDING_SENSITIVE_INPUT")
		} else if err == nil {
			recording.Default.Capture(r.WorkspaceID, str(x, "deviceId"), str(x, "action"), recordingParams)
		}
		return result, err
	case "device.screen":
		ticket, err := s.Media.Ticket(ctx, str(x, "deviceId"), int(number(x, "fps")), int(number(x, "maxSide")), str(x, "mode"), webRequest(ctx))
		if err != nil {
			return nil, err
		}
		return ticket, nil
	case "device.logs":
		return s.Logs.Open(ctx, str(x, "deviceId"), str(x, "since"), webRequest(ctx))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func (s *Server) deviceAct(ctx context.Context, params map[string]any) (any, map[string]any, error) {
	request := authority.ActRequest{
		ExpectedApp: str(params, "expectedApp"),
		Action:      str(params, "action"),
		Direction:   str(params, "direction"),
		Selector:    params["selector"],
		Text:        str(params, "text"),
		Replace:     boolean(params, "replace"),
		Key:         str(params, "key"),
	}
	if raw, supplied := params["durationMs"]; supplied {
		duration, valid := contracts.JSONInteger(raw)
		if request.Action != "longPress" || !valid || duration < 1 {
			return nil, nil, errors.New("DEVICE_LONG_PRESS_DURATION_INVALID")
		}
		request.DurationMs = &duration
	}
	if request.Action == "type" && boolean(params, "sensitive") {
		request.Sensitive = true
		request.TargetIdentity = params["targetIdentity"]
	}
	if params["x"] != nil {
		value := number(params, "x")
		request.X = &value
	}
	if params["y"] != nil {
		value := number(params, "y")
		request.Y = &value
	}
	if request.X == nil || request.Y == nil {
		request.X, request.Y = nil, nil
	}
	if to := str(params, "to"); to != "" {
		point, err := parsePoint(to)
		if err != nil {
			return nil, nil, err
		}
		request.To = point
	}
	act, err := s.Authority.ActDevice(ctx, str(params, "deviceId"), request)
	if err != nil {
		return nil, nil, err
	}
	recordingParams := params
	if act.Selector != nil {
		recordingParams = make(map[string]any, len(params))
		for key, value := range params {
			recordingParams[key] = value
		}
		recordingParams["selector"] = act.Selector
	}
	result := map[string]any{"ok": true}
	for key, value := range act.Facts {
		result[key] = value
	}
	result["execution"] = act.Execution
	return result, recordingParams, nil
}

func number(params map[string]any, key string) float64 {
	switch value := params[key].(type) {
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case json.Number:
		parsed, _ := value.Float64()
		return parsed
	}
	return 0
}

func parsePoint(raw string) (*authority.Point, error) {
	parts := strings.Split(raw, ",")
	if len(parts) != 2 {
		return nil, errors.New("DEVICE_POINT_INVALID")
	}
	x, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil {
		return nil, errors.New("DEVICE_POINT_INVALID")
	}
	y, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err != nil {
		return nil, errors.New("DEVICE_POINT_INVALID")
	}
	return &authority.Point{X: x, Y: y}, nil
}
