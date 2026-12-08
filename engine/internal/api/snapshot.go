package api

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

// workspaceViewAllowed applies the same per-workspace view rule as RPC
// methods to the event stream and run-file endpoints, which do not carry an
// APIRequest.
func (s *Server) workspaceViewAllowed(ctx context.Context, p authz.Principal, workspace string) bool {
	if workspace == "" {
		return p.IsOperator()
	}
	if !p.Has("view", workspace) {
		return false
	}
	if p.Kind != "mcp" && p.Kind != "program" {
		return true
	}
	var project contracts.Workspace
	if _, err := s.Store.Get(ctx, "workspace", workspace, &project); err != nil {
		return false
	}
	policy, _ := project.Policy[p.Kind].(map[string]any)
	return policy["view"] != false
}

func (s *Server) allowedWorkspaces(ctx context.Context, p authz.Principal) ([]contracts.Workspace, error) {
	rows, err := s.Store.List(ctx, "workspace", "")
	if err != nil {
		return nil, err
	}
	out := []contracts.Workspace{}
	for _, raw := range rows {
		var workspace contracts.Workspace
		if err = contracts.DecodeJSON(raw, &workspace); err != nil {
			return nil, err
		}
		if !p.Has("view", workspace.WorkspaceID) {
			continue
		}
		if p.Kind == "mcp" || p.Kind == "program" {
			policy, _ := workspace.Policy[p.Kind].(map[string]any)
			if policy["view"] == false {
				continue
			}
		}
		out = append(out, workspace)
	}
	return out, nil
}
