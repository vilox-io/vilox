package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func (s *Server) agentOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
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
	if boolean(r.Params, "background") && blocksHandover(r.Method) {
		return s.startAgentTurn(ctx, service, r)
	}
	return dispatchAgent(ctx, service, r)
}

func dispatchAgent(ctx context.Context, service *agentloop.Service, r contracts.APIRequest) (any, error) {
	workspace := r.WorkspaceID
	switch r.Method {
	case "agent.update":
		return service.Update(ctx, workspace, r.Params)
	case "agent.history":
		return service.History(ctx, workspace, r.Params)
	case "agent.feedback.list", "agent.feedback.get", "agent.feedback.save":
		return service.Feedback(ctx, workspace, r.Method, r.Params)
	case "agent.create":
		return service.Create(ctx, workspace, r.Params)
	case "agent.draft":
		return service.Draft(ctx, workspace, r.Params)
	case "agent.get":
		return service.Get(ctx, workspace, r.Params)
	case "agent.list":
		return service.ListView(ctx, workspace, r.Params)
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

// Background turns own a lifecycle slot beyond the HTTP response. Return
// only after the first durable write so a caller can immediately read or
// cancel this session without waiting on the model.
func (s *Server) startAgentTurn(ctx context.Context, service *agentloop.Service, r contracts.APIRequest) (any, error) {
	finish := func() {}
	if s.Runtime != nil {
		release, err := s.Runtime.Begin(false)
		if err != nil {
			return nil, err
		}
		finish = release
	}
	type response struct {
		value any
		err   error
	}
	ready := make(chan response, 1)
	service.OnStarted = func(session agentloop.Session) {
		ready <- response{value: map[string]any{
			"id": session.ID, "workspaceId": session.WorkspaceID,
			"status": session.Status, "turn": session.Turn, "revision": session.Revision,
			"mainConnectionId": session.MainConnectionID,
		}}
	}
	go func() {
		defer finish()
		value, err := dispatchAgent(context.WithoutCancel(ctx), service, r)
		if service.OnStarted != nil {
			ready <- response{value: value, err: err}
		} else if err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("background agent turn failed", "method", r.Method, "workspace", r.WorkspaceID, "type", "agent")
		}
	}()
	result := <-ready
	return result.value, result.err
}
