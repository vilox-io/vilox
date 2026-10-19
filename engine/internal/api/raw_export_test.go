package api

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"strings"
	"testing"
)

func TestRawExportRequiresLiveHumanRawScopeAndExplicitPlan(t *testing.T) {
	s, desktop := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	status, reply := request(t, s, desktop, "report.export", "w", client.RequestID(), map[string]any{"runId": "run", "profile": "full"})
	if status == 200 && reply.Error.Code == "" {
		t.Fatal("desktop without raw scope exported")
	}
	cli, err := s.Auth.Client(ctx, "raw-cli", "cli", []string{"view", "evidence.raw"})
	if err != nil {
		t.Fatal(err)
	}
	_, reply = request(t, s, cli, "report.export", "w", client.RequestID(), map[string]any{"runId": "run", "profile": "full"})
	if reply.Error.Code != "RAW_EXPORT_CONFIRMATION_REQUIRED" {
		t.Fatal(reply.Error)
	}
	mcp, err := s.Auth.Client(ctx, "raw-mcp", "mcp", []string{"view", "evidence.raw"})
	if err != nil {
		t.Fatal(err)
	}
	status, reply = request(t, s, mcp, "report.rawExportPlan", "w", client.RequestID(), map[string]any{"runId": "run", "evidenceIds": []string{"ev_one"}})
	if status != 403 || !strings.Contains(reply.Error.Code, "HUMAN_REQUIRED") {
		t.Fatal(status, reply.Error)
	}
}
