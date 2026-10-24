package authz

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

func (a *Auth) DelegateMCP(ctx context.Context, bootstrap Principal, workspace string) (map[string]any, error) {
	if (bootstrap.Kind != "mcp-bootstrap" && !bootstrap.IsOperator()) || !bootstrap.Has("bootstrap.mcp", workspace) {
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
	scopes := mcpScopes(policy)
	token := Token()
	principal := Principal{ID: store.ID("mcp"), Kind: "mcp", ParentID: bootstrap.ID, Scopes: scopes, Workspaces: []string{workspace}, TokenHash: Hash(token), ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)}
	if e := a.Store.Put(ctx, "principal", principal.ID, workspace, principal); e != nil {
		return nil, e
	}
	return map[string]any{"token": token, "expiresAt": principal.ExpiresAt, "workspaceId": workspace, "scopes": scopes}, nil
}

// A device-only MCP entry does not invent a test project. It can manage
// selected devices and read their management records, never project files,
// policies, network sessions, test execution or operator-only actions.
func (a *Auth) DelegateDevice(ctx context.Context, parent Principal) (map[string]any, error) {
	if (parent.Kind != "mcp-bootstrap" && !parent.IsOperator()) || !parent.Has("bootstrap.mcp", "") {
		return nil, errors.New("FORBIDDEN")
	}
	token := Token()
	p := Principal{ID: store.ID("mcp_device"), Kind: "mcp-device", ParentID: parent.ID, Scopes: []string{"view", "device.manage"}, Workspaces: []string{}, TokenHash: Hash(token), ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)}
	if err := a.Store.Put(ctx, "principal", p.ID, "", p); err != nil {
		return nil, err
	}
	return map[string]any{"token": token, "expiresAt": p.ExpiresAt, "scopes": p.Scopes}, nil
}
