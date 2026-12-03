package api

import (
	"context"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func (s *Server) allowedWorkspaces(ctx context.Context, p authz.Principal, includeRetired ...bool) ([]contracts.Workspace, error) {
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
		if workspace.RetiredInto != "" && (len(includeRetired) == 0 || !includeRetired[0]) {
			continue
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
