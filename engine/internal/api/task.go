package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/task"
)

func (s *Server) taskOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	workspace := r.WorkspaceID
	call := func(callCtx context.Context, ws, method string, params map[string]any) (any, error) {
		return s.dispatch(callCtx, p, contracts.APIRequest{Method: method, WorkspaceID: ws, RequestID: r.RequestID, Params: params})
	}
	service := &task.Service{
		Root: func(callCtx context.Context, ws string) (string, error) {
			var project contracts.Workspace
			_, err := s.Store.Get(callCtx, "workspace", ws, &project)
			return project.Root, err
		},
		Call: call,
		Model: func(callCtx context.Context, ws, system, prompt string) ([]byte, error) {
			return s.Model.GenerateJSON(callCtx, ws, ws, system, prompt)
		},
	}
	switch r.Method {
	case "task.plan":
		return service.Plan(ctx, workspace, r.Params)
	case "task.start":
		return service.Start(ctx, workspace, r.Params)
	case "task.get":
		return service.Get(ctx, workspace, r.Params)
	case "task.list":
		return service.List(ctx, workspace)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
