package authz

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

func (a *Auth) DelegateMCP(ctx context.Context, bootstrap Principal, workspace string) (map[string]any, error) {
	if bootstrap.Kind != "mcp-bootstrap" || !bootstrap.Has("bootstrap.mcp", workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	var w contracts.Workspace
	if _, e := a.Store.Get(ctx, "workspace", workspace, &w); e != nil {
		return nil, e
	}
	policy, _ := w.Policy["mcp"].(map[string]any)
	if policy["view"] == false {
		return nil, errors.New("MCP_PROJECT_VIEW_DENIED")
	}
	scopes := []string{"view"}
	if policy["run"] == true || policy["freeze"] == true {
		scopes = append(scopes, "run")
	}
	token := Token()
	principal := Principal{ID: store.ID("mcp"), Kind: "mcp", ParentID: bootstrap.ID, Scopes: scopes, Workspaces: []string{workspace}, TokenHash: Hash(token), ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)}
	if e := a.Store.Put(ctx, "principal", principal.ID, workspace, principal); e != nil {
		return nil, e
	}
	return map[string]any{"token": token, "expiresAt": principal.ExpiresAt, "workspaceId": workspace, "scopes": scopes}, nil
}
