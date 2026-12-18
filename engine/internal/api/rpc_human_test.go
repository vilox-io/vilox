package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func callRPC(t *testing.T, server *Server, identity transportIdentity, client string, attempt string, request contracts.APIRequest) (int, contracts.APIResponse) {
	t.Helper()
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body))
	httpRequest = httpRequest.WithContext(context.WithValue(httpRequest.Context(), transportKey{}, identity))
	if client != "" {
		httpRequest.Header.Set("X-Vilox-Client", client)
	}
	if attempt != "" {
		httpRequest.Header.Set("X-Vilox-Attempt", attempt)
	}
	recorder := httptest.NewRecorder()
	server.rpc(recorder, httpRequest)
	var response contracts.APIResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return recorder.Code, response
}

func TestAgentApproveRPCAuthorization(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspaceID := "ws-human-gate"
	workspace := contracts.Workspace{
		WorkspaceID: workspaceID,
		Name:        "Human gate",
		Root:        t.TempDir(),
		Apps:        map[string]string{},
		Policy:      map[string]any{"mcp": map[string]any{"view": true}},
		CreatedAt:   store.Now(),
	}
	if err := db.Put(ctx, "workspace", workspaceID, workspaceID, workspace); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	session := agentloop.Session{
		ID:          "agent-human-gate",
		WorkspaceID: workspaceID,
		Status:      agentloop.StatusWaitingUser,
		Target:      agentloop.Target{WorkspaceID: workspaceID},
		Pending: &agentloop.Approval{
			ID:        "approval-current",
			Kind:      "step_budget",
			Reason:    "confirm continuation",
			CreatedAt: store.Now(),
		},
		StepBudget: 24,
		Turn:       1,
		Messages:   []agentloop.Message{},
		Calls:      []agentloop.ToolCall{},
		CreatedAt:  store.Now(),
		UpdatedAt:  store.Now(),
	}
	if err := db.Put(ctx, "agent_session", session.ID, workspaceID, session); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	server := &Server{Store: db}
	approveRequest := contracts.APIRequest{
		Method:      "agent.approve",
		WorkspaceID: workspaceID,
		Params: map[string]any{
			"sessionId":  session.ID,
			"approvalId": "approval-current",
			"approved":   false,
		},
	}

	for _, tc := range []struct {
		name     string
		client   string
		attempt  string
		wantCode string
	}{
		{name: "mcp", client: "mcp", wantCode: "HUMAN_REQUIRED"},
		{name: "program", wantCode: "HUMAN_REQUIRED"},
		{name: "worker", client: "worker", attempt: "attempt-1", wantCode: "FORBIDDEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, response := callRPC(t, server, transportIdentity{Verified: true}, tc.client, tc.attempt, approveRequest)
			if status != http.StatusForbidden || response.Error.Code != tc.wantCode {
				t.Fatalf("non-operator approve = HTTP %d, code %q, message %q; want 403 %s", status, response.Error.Code, response.Error.Message, tc.wantCode)
			}
			current, err := (&agentloop.Service{Store: db}).Get(ctx, workspaceID, map[string]any{"sessionId": session.ID})
			if err != nil {
				t.Fatalf("read pending session: %v", err)
			}
			if current.Pending == nil || current.Pending.ID != "approval-current" {
				t.Fatalf("non-operator changed pending approval: %#v", current.Pending)
			}
		})
	}

	status, response := callRPC(t, server, transportIdentity{Verified: true, Operator: true}, "web", "", approveRequest)
	if status != http.StatusOK || response.Error.Code != "" {
		t.Fatalf("operator approve = HTTP %d, error %q %q; want local session decision", status, response.Error.Code, response.Error.Message)
	}
	result, ok := response.Result.(map[string]any)
	if !ok || result["status"] != agentloop.StatusObserving {
		t.Fatalf("operator approve result = %#v, want observing session", response.Result)
	}
	current, err := (&agentloop.Service{Store: db}).Get(ctx, workspaceID, map[string]any{"sessionId": session.ID})
	if err != nil {
		t.Fatalf("read decided session: %v", err)
	}
	if current.Pending != nil || current.Status != agentloop.StatusObserving {
		t.Fatalf("operator decision left session = %q/%#v, want observing without pending", current.Status, current.Pending)
	}

	status, response = callRPC(t, server, transportIdentity{Verified: true}, "mcp", "", contracts.APIRequest{
		Method:      "agent.get",
		WorkspaceID: workspaceID,
		Params:      map[string]any{"sessionId": session.ID},
	})
	if status != http.StatusOK || response.Error.Code != "" {
		t.Fatalf("mcp non-human method = HTTP %d, error %q %q; want existing scope behavior", status, response.Error.Code, response.Error.Message)
	}
}
