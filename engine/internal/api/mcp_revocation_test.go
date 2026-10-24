package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"testing"
)

func TestMCPViewRevocationAppliesToAlreadyDelegatedCredentials(t *testing.T) {
	s, _ := testAPI(t)
	s.Orchestrator = &orchestrator.Orchestrator{Store: s.Store}
	ctx := context.Background()
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"mcp": map[string]any{"view": true, "run": true}}, Evidence: map[string]any{}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	bootstrapToken, err := s.Auth.Client(ctx, "bootstrap", "mcp-bootstrap", []string{"bootstrap.mcp", "view"})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := s.Auth.Authenticate(ctx, "Bearer "+bootstrapToken)
	if err != nil {
		t.Fatal(err)
	}
	credential, err := s.Auth.DelegateMCP(ctx, principal, "w")
	if err != nil {
		t.Fatal(err)
	}
	token := credential["token"].(string)
	missingStatus, missingResult := request(t, s, token, "device.list", "", "", map[string]any{})
	if missingStatus != 403 || missingResult.Error.Code != "WORKSPACE_REQUIRED" {
		t.Fatal("bound MCP escaped its project scope through global inventory", missingStatus, missingResult.Error)
	}
	status, result := request(t, s, token, "policy.get", "w", "", map[string]any{})
	if status != 200 || result.Error.Code != "" {
		t.Fatal(status, result.Error)
	}
	w.Policy["mcp"] = map[string]any{"view": false, "run": true}
	if err = s.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	status, result = request(t, s, token, "policy.get", "w", "", map[string]any{})
	if status != 403 || result.Error.Code != "MCP_PROJECT_VIEW_DENIED" {
		t.Fatal("issued credential bypassed revoked read policy", status, result.Error)
	}
	p, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	visible, err := s.allowedWorkspaces(ctx, p)
	if err != nil || len(visible) != 0 {
		t.Fatal("revoked project metadata remained visible", visible, err)
	}
	if !p.Has("view", "w") || p.Kind != "mcp" {
		t.Fatal("test did not exercise an existing scoped credential")
	}
}
