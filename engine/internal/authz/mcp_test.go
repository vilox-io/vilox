package authz

import (
	"context"
	"slices"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestMCPDomainGrantsDoNotImplyOtherDomainsOrAcceptance(t *testing.T) {
	for _, test := range []struct {
		policy      map[string]any
		allow, deny []string
	}{
		{map[string]any{}, []string{"case.list", "network.status"}, []string{"manual.open", "network.open", "run.start", "case.freeze"}},
		{map[string]any{"device": true}, []string{"manual.open", "manual.action", "device.prepare", "device.app.install"}, []string{"network.open", "run.start", "case.freeze"}},
		{map[string]any{"network": true}, []string{"network.open", "network.apply", "network.close"}, []string{"manual.open", "run.start", "case.freeze"}},
		{map[string]any{"run": true}, []string{"case.save", "case.collect", "case.tryDraft", "run.start", "run.cancel"}, []string{"manual.open", "network.open", "case.freeze"}},
		{map[string]any{"freeze": true}, []string{"case.freeze"}, []string{"case.save", "run.start", "network.open"}},
		{map[string]any{"view": false, "device": true, "network": true, "run": true, "freeze": true}, nil, []string{"case.list", "manual.open", "network.open", "run.start", "case.freeze"}},
	} {
		scopes := mcpScopes(test.policy)
		for _, method := range test.allow {
			if !MCPAllowed(contracts.Methods[method], scopes, test.policy) {
				t.Fatal("missing domain operation", method, test.policy, scopes)
			}
		}
		for _, method := range append(test.deny, "auth.delegateProgram", "attempt.op", "engine.stop", "policy.update", "input.attest", "input.recoverRuntime") {
			if MCPAllowed(contracts.Methods[method], scopes, test.policy) {
				t.Fatal("unrelated operation granted", method, test.policy, scopes)
			}
		}
	}
}

func TestMCPDeviceAndNetworkDelegationDoesNotRequireTestRoot(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	a := New(db)
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"mcp": map[string]any{"device": true, "network": true}}}); err != nil {
		t.Fatal(err)
	}
	parentToken, err := a.Client(ctx, "bootstrap", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := a.Authenticate(ctx, "Bearer "+parentToken)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := a.DelegateMCP(ctx, parent, "w")
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !child.Has("control.manual", "w") || !child.Has("device.manage", "w") || !child.Has("network.manual", "w") || child.Has("run", "w") || child.Has("control.manual", "another") || slices.Contains(child.Scopes, "policy.admin") {
		t.Fatal(child)
	}
}
