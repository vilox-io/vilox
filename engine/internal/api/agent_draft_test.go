package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func TestAgentDraftSchemaAcceptsVisualCheckAndRequiresNodeRefOtherwise(t *testing.T) {
	valid := []map[string]any{
		{
			"sessionId": "session-1",
			"checks": []any{map[string]any{
				"condition": "visual", "expected": "The success banner is shown",
			}},
		},
		{
			"sessionId": "session-1",
			"checks": []any{map[string]any{
				"nodeRef": 1, "expected": "Home",
			}},
		},
		{
			"sessionId": "session-1",
			"checks": []any{map[string]any{
				"observationId": "call_obs", "condition": "visual", "expected": "The success banner is shown",
			}},
		},
	}
	for index, params := range valid {
		if err := contracts.Validate("method:agent.draft", params); err != nil {
			t.Fatalf("valid agent.draft params[%d] rejected: %v", index, err)
		}
	}
	invalid := []struct {
		name  string
		check map[string]any
	}{
		{name: "empty visual expectation", check: map[string]any{"condition": "visual", "expected": ""}},
		{name: "missing visual expectation", check: map[string]any{"condition": "visual"}},
		{name: "boolean visual expectation", check: map[string]any{"condition": "visual", "expected": true}},
		{name: "missing nodeRef for text", check: map[string]any{"condition": "text", "expected": "Home"}},
		{name: "missing nodeRef for default text", check: map[string]any{"expected": "Home"}},
		{name: "unsupported condition", check: map[string]any{"nodeRef": 1, "condition": "regex", "expected": "Home"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"sessionId": "session-1", "checks": []any{tc.check}}
			if err := contracts.Validate("method:agent.draft", params); err == nil {
				t.Fatalf("invalid agent.draft check %#v accepted", tc.check)
			}
		})
	}
}

func TestAgentDraftDispatchReturnsProvenanceAndVisualCheck(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DB.Close() })
	workspace := "ws-api-draft"
	session := agentloop.Session{
		ID:          "session-api-draft",
		WorkspaceID: workspace,
		Title:       "API draft",
		Target:      agentloop.Target{AppID: "app.api"},
		Calls: []agentloop.ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: json.RawMessage(`{"appId":"com.example.app"}`)},
			{
				ID: "call_obs", Method: "device.observe", Status: "done",
				Evidence: []agentloop.EvidenceRef{{Kind: "screenshot", Ref: "ev_api"}},
			},
		},
	}
	if err := db.Put(context.Background(), "agent_session", session.ID, workspace, session); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{
		"sessionId": session.ID,
		"checks": []any{map[string]any{
			"observationId": "call_obs", "condition": "visual", "expected": "The success banner is shown",
		}},
	}
	if err := contracts.Validate("method:agent.draft", params); err != nil {
		t.Fatalf("agent.draft params rejected: %v", err)
	}
	server := &Server{Store: db}
	result, err := server.dispatch(context.Background(), authz.Operator(), contracts.APIRequest{
		Method: "agent.draft", WorkspaceID: workspace, Params: params,
	})
	if err != nil {
		t.Fatalf("dispatch agent.draft: %v", err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if decoded["verified"] != false || decoded["checkCount"] != float64(1) {
		t.Fatalf("draft summary = %#v", decoded)
	}
	source, _ := decoded["source"].(string)
	for _, want := range []string{
		`await context.agent.check("The success banner is shown", "check1");`,
		`requires: {"check1":"visual"}`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
	provenance, ok := decoded["provenance"].(map[string]any)
	if !ok {
		t.Fatalf("provenance missing or invalid: %#v", decoded["provenance"])
	}
	if provenance["sessionId"] != session.ID {
		t.Fatalf("provenance.sessionId = %#v", provenance["sessionId"])
	}
	actions, _ := provenance["actions"].([]any)
	if len(actions) != 1 {
		t.Fatalf("provenance.actions = %#v", provenance["actions"])
	}
	action, _ := actions[0].(map[string]any)
	if action["callId"] != "call_launch" || action["operation"] != "launch" || action["step"] != float64(0) {
		t.Fatalf("action provenance = %#v", action)
	}
	checks, _ := provenance["checks"].([]any)
	if len(checks) != 1 {
		t.Fatalf("provenance.checks = %#v", provenance["checks"])
	}
	check, _ := checks[0].(map[string]any)
	if check["obligationId"] != "check1" || check["condition"] != "visual" ||
		check["authorSource"] != "author" || check["observationId"] != "call_obs" {
		t.Fatalf("check provenance = %#v", check)
	}
	refs, _ := check["evidenceRefs"].([]any)
	if len(refs) != 1 || refs[0] != "ev_api" {
		t.Fatalf("check evidenceRefs = %#v", check["evidenceRefs"])
	}
}
