package authz

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Program domains grant existing Engine capabilities within one workspace;
// they do not create another resource owner or an author-worker identity.
var programDomains = map[string][]string{
	"view":    {"view"},
	"device":  {"control.manual", "device.manage"},
	"network": {"network.manual"},
	"run":     {"run"},
}

func programDomain(scope string) string {
	for domain, scopes := range programDomains {
		if slices.Contains(scopes, scope) {
			return domain
		}
	}
	return ""
}

// ProgramAllowed also applies current workspace policy to an existing grant.
// Internal delegation and interactive actions are never program operations.
func ProgramAllowed(method string, info contracts.MethodInfo, scopes []string, policy map[string]any) bool {
	domain := programDomain(info.Scope)
	return domain != "" && !strings.HasPrefix(method, "auth.") && !info.Human &&
		slices.Contains(scopes, info.Scope) && policy["view"] != false && (domain == "view" || policy[domain] == true)
}

func programParent(parent Principal, workspace string) bool {
	return (parent.IsOperator() || parent.Kind == "cli" || parent.Kind == "desktop") && workspace != "" && parent.Has("view", workspace)
}

func (a *Auth) DelegateProgram(ctx context.Context, parent Principal, workspace string, requested []string) (map[string]any, error) {
	if !programParent(parent, workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	var w contracts.Workspace
	revision, err := a.Store.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return nil, err
	}
	policy, _ := w.Policy["program"].(map[string]any)
	if policy["view"] == false {
		return nil, errors.New("PROGRAM_PROJECT_VIEW_DENIED")
	}
	scopes := []string{"view"}
	for _, domain := range requested {
		capabilities, known := programDomains[domain]
		if !known {
			return nil, errors.New("PROGRAM_SCOPE_INVALID")
		}
		if domain != "view" && policy[domain] != true {
			return nil, errors.New("PROGRAM_SCOPE_DENIED")
		}
		for _, scope := range capabilities {
			if !parent.Has(scope, workspace) {
				return nil, errors.New("PROGRAM_SCOPE_DENIED")
			}
			if !slices.Contains(scopes, scope) {
				scopes = append(scopes, scope)
			}
		}
	}
	sort.Strings(scopes)
	token := Token()
	p := Principal{ID: store.ID("program"), Kind: "program", ParentID: parent.ID, Scopes: scopes, Workspaces: []string{workspace}, TokenHash: Hash(token), ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)}
	if err := a.Store.Batch(ctx, []store.Doc{
		{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true},
		{Kind: "principal", ID: p.ID, Workspace: workspace, Value: p, CreateOnly: true},
	}, "", "", nil); err != nil {
		return nil, err
	}
	return map[string]any{"principalId": p.ID, "token": token, "expiresAt": p.ExpiresAt, "workspaceId": workspace, "scopes": scopes}, nil
}

func (a *Auth) RevokeProgram(ctx context.Context, parent Principal, workspace, id string) error {
	if !programParent(parent, workspace) {
		return errors.New("FORBIDDEN")
	}
	var p Principal
	revision, err := a.Store.Get(ctx, "principal", id, &p)
	if err != nil {
		return err
	}
	if p.Kind != "program" || p.ParentID != parent.ID || len(p.Workspaces) != 1 || p.Workspaces[0] != workspace {
		return errors.New("FORBIDDEN")
	}
	p.Revoked = true
	return a.Store.Batch(ctx, []store.Doc{{Kind: "principal", ID: p.ID, Workspace: workspace, Value: p, Expected: &revision}}, "auth.program_revoked", p.ID, nil)
}
