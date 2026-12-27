package main

import (
	"context"
	"errors"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func TestMCPToolsListExcludesAgentApprove(t *testing.T) {
	connection := &mcpConnection{bootstrap: func(context.Context) (*client.Client, error) {
		t.Fatal("tools/list must not connect to Engine")
		return nil, nil
	}}
	result, rpcErr := connection.handle(context.Background(), mcpRequest{Method: "tools/list"})
	if rpcErr != nil {
		t.Fatalf("tools/list error = %#v", rpcErr)
	}
	payload, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("tools/list result = %#v", result)
	}
	tools, _ := payload["tools"].([]any)
	found := false
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if tool["name"] != "vilox_agent" {
			continue
		}
		found = true
		schema, _ := tool["inputSchema"].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		action, _ := properties["action"].(map[string]any)
		actions, _ := action["enum"].([]string)
		for _, candidate := range actions {
			if candidate == "approve" {
				t.Fatal("tools/list exposes vilox_agent approve")
			}
		}
	}
	if !found {
		t.Fatal("tools/list missing vilox_agent")
	}
}

func TestMCPDirectAgentApproveDoesNotForward(t *testing.T) {
	bootstrapped := false
	connection := &mcpConnection{bootstrap: func(context.Context) (*client.Client, error) {
		bootstrapped = true
		return nil, errors.New("bootstrap must not run")
	}}
	result, rpcErr := connection.handle(context.Background(), mcpRequest{
		Method: "tools/call",
		Params: map[string]any{
			"name": "vilox_agent",
			"arguments": map[string]any{
				"action": "approve",
				"params": map[string]any{
					"sessionId":  "session-1",
					"approvalId": "approval-1",
					"approved":   true,
				},
			},
		},
	})
	if result != nil {
		t.Fatalf("direct approve result = %#v, want nil", result)
	}
	details, ok := rpcErr.(map[string]any)
	if !ok || details["code"] != -32602 || details["message"] != "Unknown tool action" {
		t.Fatalf("direct approve error = %#v, want Unknown tool action", rpcErr)
	}
	for method, info := range contracts.Methods {
		if info.MCP != "" {
			continue
		}
		result, rpcErr := connection.handle(t.Context(), mcpRequest{
			Method: "tools/call",
			Params: map[string]any{"arguments": map[string]any{"action": method}},
		})
		if result != nil || rpcErr == nil {
			t.Fatalf("method outside the MCP catalog was accepted: %s", method)
		}
	}
	if bootstrapped {
		t.Fatal("unmapped action forwarded to Engine bootstrap")
	}
}

func TestCLIRetainsLocalAgentApprove(t *testing.T) {
	method, count := catalogMethod([]string{"agent", "approve"})
	if method != "agent.approve" || count != 2 {
		t.Fatalf("catalogMethod(agent approve) = %q, %d; want agent.approve, 2", method, count)
	}
}

func newLocalApprovalService(t *testing.T) *agentloop.Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &agentloop.Service{Store: db, Activities: &agentloop.Activities{}}
}

func createPendingCaseSave(t *testing.T, service *agentloop.Service, workspace string) agentloop.Session {
	t.Helper()
	service.Generate = func(context.Context, string, string, string, string, map[string]any) ([]byte, error) {
		return []byte(`{"type":"tool","method":"case.save","params":{"path":"cases/demo.vilox.ts","createOnly":true,"source":"export default {}\n"}}`), nil
	}
	session, err := service.Create(context.Background(), workspace, map[string]any{"text": "save demo case"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if session.Status != agentloop.StatusWaitingUser || session.Pending == nil {
		t.Fatalf("created session = %q/%#v, want waiting_user with pending", session.Status, session.Pending)
	}
	return session
}

func TestLocalOperatorApprovalConsumesCurrentPendingOnce(t *testing.T) {
	service := newLocalApprovalService(t)
	workspace := "ws-local-approve"
	pendingSession := createPendingCaseSave(t, service, workspace)
	approvalID := pendingSession.Pending.ID

	calls := 0
	var calledMethod string
	service.Call = func(_ context.Context, _, method string, _ map[string]any) (any, error) {
		calls++
		calledMethod = method
		return map[string]any{"ok": true}, nil
	}
	service.Generate = func(context.Context, string, string, string, string, map[string]any) ([]byte, error) {
		return []byte(`{"type":"done","text":"saved","result":{"summary":"saved"}}`), nil
	}

	if _, err := service.Approve(context.Background(), workspace, map[string]any{
		"sessionId": pendingSession.ID, "approvalId": "approval-superseded", "approved": true,
	}); err == nil || err.Error() != "AGENT_APPROVAL_SUPERSEDED" {
		t.Fatalf("superseded approve error = %v, want AGENT_APPROVAL_SUPERSEDED", err)
	}
	if calls != 0 {
		t.Fatalf("superseded approval dispatched %d calls", calls)
	}
	current, err := service.Get(context.Background(), workspace, map[string]any{"sessionId": pendingSession.ID})
	if err != nil {
		t.Fatalf("get current session: %v", err)
	}
	if current.Status != agentloop.StatusWaitingUser || current.Pending == nil || current.Pending.ID != approvalID {
		t.Fatalf("superseded approval changed current pending: %q %#v", current.Status, current.Pending)
	}

	approved, err := service.Approve(context.Background(), workspace, map[string]any{
		"sessionId": pendingSession.ID, "approvalId": approvalID, "approved": true,
	})
	if err != nil {
		t.Fatalf("local approve: %v", err)
	}
	if calls != 1 || calledMethod != "case.save" {
		t.Fatalf("approved dispatch = %d calls, method %q; want 1 case.save", calls, calledMethod)
	}
	if approved.Status != agentloop.StatusDone || approved.Pending != nil {
		t.Fatalf("approved session = %q/%#v, want done without pending", approved.Status, approved.Pending)
	}

	if _, err := service.Approve(context.Background(), workspace, map[string]any{
		"sessionId": pendingSession.ID, "approvalId": approvalID, "approved": true,
	}); err == nil || err.Error() != "AGENT_APPROVAL_NOT_PENDING" {
		t.Fatalf("repeat approve error = %v, want AGENT_APPROVAL_NOT_PENDING", err)
	}
	if calls != 1 {
		t.Fatalf("repeat approve dispatched %d calls, want 1", calls)
	}
}

func TestLocalOperatorDenialConsumesCurrentPendingOnce(t *testing.T) {
	service := newLocalApprovalService(t)
	workspace := "ws-local-deny"
	pendingSession := createPendingCaseSave(t, service, workspace)
	approvalID := pendingSession.Pending.ID
	calls := 0
	service.Call = func(context.Context, string, string, map[string]any) (any, error) {
		calls++
		return nil, nil
	}

	denied, err := service.Approve(context.Background(), workspace, map[string]any{
		"sessionId": pendingSession.ID, "approvalId": approvalID, "approved": false,
	})
	if err != nil {
		t.Fatalf("local deny: %v", err)
	}
	if denied.Status != agentloop.StatusFailed || denied.Error != "AGENT_APPROVAL_DENIED" || denied.Pending != nil {
		t.Fatalf("denied session = %q/%q/%#v", denied.Status, denied.Error, denied.Pending)
	}
	if calls != 0 {
		t.Fatalf("denied approval dispatched %d calls", calls)
	}
	if _, err := service.Approve(context.Background(), workspace, map[string]any{
		"sessionId": pendingSession.ID, "approvalId": approvalID, "approved": false,
	}); err == nil || err.Error() != "AGENT_APPROVAL_NOT_PENDING" {
		t.Fatalf("repeat deny error = %v, want AGENT_APPROVAL_NOT_PENDING", err)
	}
}
