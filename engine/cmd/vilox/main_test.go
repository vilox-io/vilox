package main

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mcpMessage(id int, method string, params map[string]any) string {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return string(raw) + "\n"
}

type mcpRoundTripper func(*http.Request) (*http.Response, error)

func (f mcpRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMCPMismatchedHostCannotDelegateOrExposeProjectTools(t *testing.T) {
	delegations := 0
	root := client.New("unused", "bootstrap-secret")
	root.HTTP = &http.Client{Transport: mcpRoundTripper(func(r *http.Request) (*http.Response, error) {
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Method != "studio.status" {
			delegations++
			t.Errorf("effect after incompatible handshake: %s", request.Method)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"protocolVersion":"1.0.0","schemaHash":"stale"}}`)), Header: http.Header{}}, nil
	})}
	script := mcpMessage(1, "initialize", nil) + mcpTool(2, "workspace_select", map[string]any{"workspaceId": "one"}) + mcpMessage(3, "tools/list", nil)
	replies, _, _ := mcpReplies(t, script, "", func() (*client.Client, error) { return root, nil })
	if delegations != 0 || !hasText(replies[2], "STUDIO_SCHEMA_MISMATCH") || len(toolNames(t, replies[3])) != 3 {
		t.Fatal(replies, delegations)
	}
}
func mcpTool(id int, name string, args map[string]any) string {
	return mcpMessage(id, "tools/call", map[string]any{"name": name, "arguments": args})
}
func mcpReplies(t *testing.T, script, workspace string, bootstrap func() (*client.Client, error)) (map[int]map[string]any, []string, string) {
	t.Helper()
	var out bytes.Buffer
	if code := serveMCP(strings.NewReader(script), &out, bootstrap, workspace); code != 0 {
		t.Fatalf("MCP exit %d: %s", code, out.String())
	}
	replies := map[int]map[string]any{}
	notifications := []string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatal(err)
		}
		if id, ok := msg["id"].(float64); ok {
			replies[int(id)] = msg
		} else if method, ok := msg["method"].(string); ok {
			notifications = append(notifications, method)
		}
	}
	return replies, notifications, out.String()
}
func toolNames(t *testing.T, reply map[string]any) map[string]bool {
	t.Helper()
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatal(reply)
	}
	names := map[string]bool{}
	for _, raw := range result["tools"].([]any) {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	return names
}
func hasText(reply map[string]any, text string) bool {
	raw, _ := json.Marshal(reply)
	return bytes.Contains(raw, []byte(text))
}
func testMCPHost(t *testing.T) (*client.Client, string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	auth := authz.New(db, keys)
	for _, id := range []string{"one", "two", "denied"} {
		policy := map[string]any{"mcp": map[string]any{"view": id != "denied", "run": id == "one" || id == "two", "freeze": false}}
		if id == "one" {
			policy["mcp"].(map[string]any)["actions"] = []string{"case.save", "case.planDraft", "case.freeze", "manual.open", "policy.update"}
		}
		if err = db.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Name: id, Root: t.TempDir(), Policy: policy}); err != nil {
			t.Fatal(err)
		}
	}
	token, err := auth.Client(ctx, "mcp-root", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "vilox-mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	server := &api.Server{Store: db, Auth: auth, Privacy: priv, Orchestrator: &orchestrator.Orchestrator{Store: db}, TestMode: true, Socket: filepath.Join(dir, "host.sock")}
	lifetime, cancel := context.WithCancel(ctx)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- server.Serve(lifetime, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return client.New(server.Socket, token), token
}
func TestMCPBootstrapInitializesWithoutHostOrAmbientWorkspace(t *testing.T) {
	called := 0
	bootstrap := func() (*client.Client, error) { called++; return nil, errors.New("STUDIO_UNAVAILABLE") }
	script := mcpMessage(1, "initialize", nil) + mcpMessage(2, "tools/list", nil) + mcpMessage(3, "resources/list", nil) + mcpTool(4, "run_list", map[string]any{"params": map[string]any{}})
	replies, notifications, _ := mcpReplies(t, script, "", bootstrap)
	if called != 0 {
		t.Fatalf("bootstrap touched before explicit read/selection: %d", called)
	}
	names := toolNames(t, replies[2])
	if len(names) != 3 || !names["workspace_select"] || !names["workspace_list"] || !names["studio_status"] {
		t.Fatal(names)
	}
	if replies[1]["error"] != nil || !hasText(replies[4], "MCP_WORKSPACE_REQUIRED") || len(notifications) != 0 {
		t.Fatal(replies, notifications)
	}
}
func TestMCPActualHostSelectionPolicyAndFixedScope(t *testing.T) {
	root, secret := testMCPHost(t)
	boot := func() (*client.Client, error) { return root, nil }
	empty := map[string]any{"params": map[string]any{}}
	script := mcpMessage(1, "initialize", nil) + mcpTool(2, "workspace_list", empty) + mcpTool(3, "workspace_select", map[string]any{"workspaceId": "denied"}) + mcpTool(4, "workspace_select", map[string]any{"workspaceId": "one"}) + mcpMessage(5, "tools/list", nil) + mcpTool(6, "run_list", empty) + mcpTool(7, "workspace_select", map[string]any{"workspaceId": "two"}) + mcpTool(8, "run_list", map[string]any{"workspaceId": "two", "params": map[string]any{}}) + mcpTool(9, "policy_update", empty) + mcpTool(10, "workspace_list", empty) + mcpTool(11, "workspace_select", map[string]any{"workspaceId": "one"})
	replies, notifications, out := mcpReplies(t, script, "", boot)
	if !hasText(replies[3], "MCP_PROJECT_VIEW_DENIED") || hasText(replies[4], "isError") || hasText(replies[6], "isError") {
		t.Fatal(replies)
	}
	names := toolNames(t, replies[5])
	if !names["run_list"] || !names["create_fix_brief"] || !names["verification_submit"] || !names["verification_status"] || !names["verification_report"] || names["case_save"] || names["case_planDraft"] || names["case_collect"] || names["run_start"] || names["case_freeze"] || names["manual_open"] || names["manual_input"] || names["policy_update"] {
		t.Fatal(names)
	}
	if !hasText(replies[7], "WORKSPACE_SCOPE_LOCKED") || replies[8]["error"] == nil || replies[9]["error"] == nil || hasText(replies[10], "two") || hasText(replies[11], "isError") {
		t.Fatal(replies)
	}
	if fmt.Sprint(notifications) != "[notifications/tools/list_changed notifications/resources/list_changed]" {
		t.Fatal(notifications)
	}
	if strings.Contains(out, secret) || strings.Contains(out, `"token"`) {
		t.Fatal("credential leaked")
	}
}
func TestMCPExplicitScopeCannotBeReplacedAndRunListingMatchesPolicy(t *testing.T) {
	root, _ := testMCPHost(t)
	boot := func() (*client.Client, error) { return root, nil }
	script := mcpMessage(1, "initialize", nil) + mcpMessage(2, "tools/list", nil) + mcpTool(3, "workspace_select", map[string]any{"workspaceId": "one"})
	replies, _, _ := mcpReplies(t, script, "two", boot)
	names := toolNames(t, replies[2])
	if !names["verification_submit"] || !names["verification_status"] || !names["verification_report"] || names["run_start"] || names["explore_start"] || names["case_freeze"] {
		t.Fatal(names)
	}
	if !hasText(replies[3], "WORKSPACE_SCOPE_LOCKED") {
		t.Fatal(replies[3])
	}
	// An unavailable explicitly requested workspace is never substituted.
	replies, _, _ = mcpReplies(t, mcpMessage(1, "initialize", nil)+mcpTool(2, "workspace_select", map[string]any{"workspaceId": "two"}), "missing", boot)
	if replies[1]["error"] != nil || !hasText(replies[2], "WORKSPACE_SCOPE_LOCKED") {
		t.Fatal(replies)
	}
}

func TestMCPExplicitDraftActionReachesHostWithoutGrantingHumanMethods(t *testing.T) {
	root, _ := testMCPHost(t)
	params := map[string]any{"title": "draft written via MCP", "sourceKind": "flow", "source": "case: draft\nsteps:\n  - launch\n"}
	script := mcpTool(1, "workspace_select", map[string]any{"workspaceId": "one"}) +
		mcpTool(2, "case_save", map[string]any{"params": params}) +
		mcpTool(3, "case_list", map[string]any{"params": map[string]any{}}) +
		mcpTool(4, "case_collect", map[string]any{"params": map[string]any{"entryPoints": []string{"any.vilox.ts"}}}) +
		mcpTool(5, "manual_open", map[string]any{"params": map[string]any{"deviceId": "unowned"}})
	replies, _, _ := mcpReplies(t, script, "", func() (*client.Client, error) { return root, nil })
	if replies[2]["error"] == nil || !hasText(replies[3], "drafts") || replies[4]["error"] == nil || replies[5]["error"] == nil {
		t.Fatal(replies)
	}
}
