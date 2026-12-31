package api

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (s *Server) captureOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Net == nil {
		return nil, errors.New("NETPLANE_UNAVAILABLE")
	}
	switch r.Method {
	case "capture.start", "capture.stop":
		if sessionID := str(r.Params, "studioSessionId"); sessionID != "" {
			s.captureSessionsMu.Lock()
			defer s.captureSessionsMu.Unlock()
			if s.captureSessions[sessionID] != r.WorkspaceID {
				return nil, errors.New("CAPTURE_STUDIO_SESSION_DISCONNECTED")
			}
		}
		return s.changeCapture(ctx, r.Method, r.WorkspaceID, r.Params)
	case "capture.flows":
		since, err := integerParam(r.Params, "sinceSeq")
		if err != nil {
			return nil, err
		}
		deviceID, query := str(r.Params, "deviceId"), str(r.Params, "query")
		flows := s.Net.CaptureFlows(r.WorkspaceID, deviceID, query, since)
		if !boolean(r.Params, "includeHistory") || since != 0 {
			return flows, nil
		}
		workspace, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		archived, err := rundir.RecentFlows(workspace.Root, 20)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]int, len(flows))
		for index := range flows {
			byID[flows[index].FlowID] = index
		}
		needle := strings.ToLower(query)
		for _, flow := range archived {
			if deviceID != "" && flow.DeviceID != deviceID {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(flow.URL), needle) && !strings.Contains(strings.ToLower(flow.URLPreview), needle) {
				cell := *flow.RunCell
				raw, err := rundir.ReadFlowArtifact(workspace.Root, cell, flow.FlowID)
				if err != nil {
					if errors.Is(err, rundir.ErrRunFlowDetailUnavailable) {
						continue
					}
					return nil, err
				}
				detail, err := netplane.UnmarshalFlowArtifact(raw)
				if err != nil {
					return nil, err
				}
				if !strings.Contains(strings.ToLower(detail.RequestBody), needle) && !strings.Contains(strings.ToLower(detail.ResponseBody), needle) {
					continue
				}
			}
			if index, exists := byID[flow.FlowID]; exists {
				// A late live response can differ from the archived attempt.
				// Keep the summary and its detail pointer from the same source.
				flows[index] = flow
				continue
			}
			byID[flow.FlowID] = len(flows)
			flows = append(flows, flow)
		}
		return flows, nil
	case "capture.clear":
		if err := s.Net.ClearCapture(r.WorkspaceID, str(r.Params, "deviceId")); err != nil {
			return nil, err
		}
		return map[string]any{"cleared": true}, nil
	case "capture.flow":
		flow, err := s.captureFlowSource(ctx, r.WorkspaceID, r.Params)
		if err != nil {
			return nil, err
		}
		return s.Net.PresentFlow(r.WorkspaceID, flow), nil
	case "capture.ca":
		deviceID := str(r.Params, "deviceId")
		if deviceID == "" {
			return s.Net.CaptureCAForDevice(ctx, nil)
		}
		return s.Authority.InstallDeviceCA(ctx, deviceID, s.Net.CaptureCAForDevice)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// Agent sessions own their own lifecycle. Browser sessions are checked
// against the event stream before entering this shared manual path.
func (s *Server) changeCapture(ctx context.Context, method, workspace string, params map[string]any) (any, error) {
	deviceID := str(params, "deviceId")
	if deviceID == "" {
		return nil, errors.New("DEVICE_ID_REQUIRED")
	}
	sessionID := str(params, "studioSessionId")
	var proxy string
	var err error
	if method == "capture.start" {
		proxy, err = s.Net.StartManualDevice(ctx, deviceID, workspace, sessionID)
	} else {
		proxy, err = s.Net.StopManualDevice(ctx, deviceID, workspace, sessionID)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"proxy": proxy}, nil
}

func (s *Server) captureFlowSource(ctx context.Context, workspace string, params map[string]any) (netplane.Flow, error) {
	flowID := str(params, "flowId")
	rawCell, present := params["runCell"]
	if !present {
		return s.Net.RawFlow(workspace, flowID)
	}
	cell, err := decodeParams[contracts.RunFlowCell](rawCell)
	if err != nil {
		return netplane.Flow{}, err
	}
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return netplane.Flow{}, err
	}
	raw, err := rundir.ReadFlowArtifact(w.Root, cell, flowID)
	if err != nil {
		return netplane.Flow{}, err
	}
	flow, err := netplane.UnmarshalFlowArtifact(raw)
	if err != nil {
		return netplane.Flow{}, err
	}
	if flow.FlowID != flowID || flow.DeviceID != cell.DeviceID {
		return netplane.Flow{}, errors.New("RUN_FLOW_REFERENCE_INVALID")
	}
	return flow, nil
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
