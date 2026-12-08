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
		Store:    s.Store,
		Evidence: s.Evidence,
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
			return s.dispatch(callCtx, p, contracts.APIRequest{Method: method, WorkspaceID: ws, RequestID: r.RequestID, Params: params})
		},
		Model: func(callCtx context.Context, ws, system, prompt string) ([]byte, error) {
			return s.Model.GenerateJSON(callCtx, ws, ws, system, prompt)
		},
	}
	switch r.Method {
	case "agent.create":
		return service.Create(ctx, workspace, r.Params)
	case "agent.get":
		return service.Get(ctx, workspace, r.Params)
	case "agent.list":
		return service.List(ctx, workspace)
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
