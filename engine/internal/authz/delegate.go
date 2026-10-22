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

// Wright commands get a revocable single-project credential, never the local
// CLI credential, manual control, policy administration or human privileges.
func (a *Auth) DelegateWright(ctx context.Context, parent Principal, workspace string) (map[string]any, error) {
	if (parent.Kind != "cli" && parent.Kind != "desktop") || workspace == "" || !parent.Has("run", workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	var w contracts.Workspace
	if _, err := a.Store.Get(ctx, "workspace", workspace, &w); err != nil {
		return nil, err
	}
	token := Token()
	p := Principal{ID: store.ID("wright"), Kind: "wright", ParentID: parent.ID, Scopes: []string{"view", "run"}, Workspaces: []string{workspace}, TokenHash: Hash(token), ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)}
	if err := a.Store.Put(ctx, "principal", p.ID, workspace, p); err != nil {
		return nil, err
	}
	return map[string]any{"principalId": p.ID, "token": token, "expiresAt": p.ExpiresAt, "workspaceId": workspace, "root": w.Root}, nil
}

func (a *Auth) RevokeWright(ctx context.Context, parent Principal, workspace, id string) error {
	if (parent.Kind != "cli" && parent.Kind != "desktop") || workspace == "" || !parent.Has("run", workspace) {
		return errors.New("FORBIDDEN")
	}
	var p Principal
	revision, err := a.Store.Get(ctx, "principal", id, &p)
	if err != nil {
		return err
	}
	if p.Kind != "wright" || p.ParentID != parent.ID || len(p.Workspaces) != 1 || p.Workspaces[0] != workspace {
		return errors.New("FORBIDDEN")
	}
	p.Revoked = true
	return a.Store.Batch(ctx, []store.Doc{{Kind: "principal", ID: p.ID, Workspace: workspace, Value: p, Expected: &revision}}, "auth.wright_revoked", p.ID, nil)
}
