package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func (s *Server) agentOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	workspace := r.WorkspaceID
	service := &agentloop.Service{
		Activities:     &s.agentActivities,
		ReleaseCapture: s.Net.StopStudioSession,
		Store:          s.Store,
		Evidence:       s.Evidence,
		DescribeScreen: s.Model.DescribeScreen,
		Call: func(callCtx context.Context, ws, method string, params map[string]any) (any, error) {
			info, ok := contracts.Methods[method]
			if !ok {
				return nil, errors.New("UNKNOWN_METHOD")
			}
			if err := contracts.Validate("method:"+method, params); err != nil {
				return nil, errors.New("INVALID_METHOD_PARAMETERS")
			}
			if err := p.Require(info.Scope, ws, false); err != nil {
				return nil, err
			}
			if s.AdmissionFrozen() && blocksHandover(method) {
				return nil, errors.New("ENGINE_UPDATE_HANDOVER")
			}
			if method == "capture.start" || method == "capture.stop" {
				if s.Net == nil {
					return nil, errors.New("NETPLANE_UNAVAILABLE")
				}
				id := str(params, "deviceId")
				owner := str(params, "studioSessionId")
				if method == "capture.stop" {
					err := s.Net.StopStudioDevice(callCtx, id, ws, owner)
					return map[string]any{"ok": err == nil}, err
				}
				device, err := s.Authority.LiveDevice(callCtx, id)
				if err != nil {
					return nil, err
				}
				proxy, err := s.Net.EnsureStudioDevice(callCtx, device, ws, owner)
				return map[string]any{"proxy": proxy}, err
			}
			if method == "device.observe" && !boolean(params, "pixels") {
				observation, err := s.Authority.ObserveProjection(callCtx, str(params, "deviceId"), contracts.ObserveTree)
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"tree": observation.Tree, "appId": observation.AppID, "stale": observation.Stale,
					"source": observation.Source, "capturedAt": observation.CapturedAt,
				}, nil
			}
			return s.dispatch(callCtx, p, contracts.APIRequest{Method: method, WorkspaceID: ws, RequestID: r.RequestID, Params: params})
		},
		Generate: s.Model.GenerateJSON,
		Decide:   s.Model.DecideJSON,
	}
	switch r.Method {
	case "agent.create":
		return service.Create(ctx, workspace, r.Params)
	case "agent.draft":
		return service.Draft(ctx, workspace, r.Params)
	case "agent.get":
		return service.Get(ctx, workspace, r.Params)
	case "agent.list":
		return service.List(ctx, workspace)
	case "agent.demonstrate":
		return service.Demonstrate(ctx, workspace, r.Params)
	case "agent.message":
		return service.Message(ctx, workspace, r.Params)
	case "agent.step":
		return service.Step(ctx, workspace, r.Params)
	case "agent.approve":
		return service.Approve(ctx, workspace, r.Params)
	case "agent.cancel":
		return service.Cancel(ctx, workspace, r.Params)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
