package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testAPI(t *testing.T) (*Server, string) {
	t.Helper()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	ev, e := evidence.New(db)
	if e != nil {
		t.Fatal(e)
	}
	auth := authz.New(db)
	token, e := auth.Client(context.Background(), "desktop", "desktop", []string{"view", "policy.admin", "run", "control.manual", "network.manual"})
	if e != nil {
		t.Fatal(e)
	}
	return &Server{Store: db, Auth: auth, Evidence: ev}, token
}
func request(t *testing.T, s *Server, token, method, workspace, id string, params map[string]any) (int, contracts.APIResponse) {
	t.Helper()
	body, _ := json.Marshal(contracts.APIRequest{Method: method, WorkspaceID: workspace, RequestID: id, Params: params})
	r := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.rpc(response, r)
	var parsed contracts.APIResponse
	if e := json.NewDecoder(response.Body).Decode(&parsed); e != nil {
		t.Fatal(e)
	}
	return response.Code, parsed
}
func TestRPCIdempotencyPreservesOriginalCachedResponse(t *testing.T) {
	s, token := testAPI(t)
	params := map[string]any{"name": "private-workspace-label", "root": t.TempDir(), "apps": map[string]string{"android": "example.app"}}
	id := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.Repeat("x", 20))
	status, first := request(t, s, token, "workspace.create", "", id, params)
	if status != 200 || first.Error.Code != "" {
		t.Fatal(status, first.Error)
	}
	_, second := request(t, s, token, "workspace.create", "", id, params)
	a, _ := json.Marshal(first.Result)
	b, _ := json.Marshal(second.Result)
	if string(a) != string(b) {
		t.Fatal("mutation reexecuted")
	}
	var cached []byte
	if e := s.Store.DB.QueryRow("SELECT result FROM requests WHERE id=?", id).Scan(&cached); e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(cached, []byte("private-workspace-label")) || bytes.Contains(cached, []byte("ciphertext")) {
		t.Fatal("cached result did not preserve the original response")
	}
	params["name"] = "other"
	status, conflict := request(t, s, token, "workspace.create", "", id, params)
	if status != 409 || conflict.Error.Code != "IDEMPOTENCY_CONFLICT" {
		t.Fatal(status, conflict.Error)
	}
}
func TestRPCWorkspaceAndBootstrapBoundaries(t *testing.T) {
	s, token := testAPI(t)
	status, response := request(t, s, token, "run.list", "", "", map[string]any{})
	if status != 400 || response.Error.Code != "WORKSPACE_REQUIRED" {
		t.Fatal(status, response.Error)
	}
	bootstrap, e := s.Auth.Client(context.Background(), "mcp-root", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if e != nil {
		t.Fatal(e)
	}
	status, response = request(t, s, bootstrap, "case.collect", "w", store.ID("request"), map[string]any{"entryPoints": []string{"arbitrary.vilox.ts"}})
	if status != 403 || response.Error.Code != "MCP_PROJECT_DELEGATION_REQUIRED" {
		t.Fatal(status, response.Error)
	}
	r := httptest.NewRequest("POST", "/rpc", strings.NewReader(`{"method":"studio.status","params":{}}`))
	w := httptest.NewRecorder()
	s.rpc(w, r)
	if w.Code != 401 {
		t.Fatal("unauthenticated local request accepted")
	}
}
func TestDelegationIsExactlyOneWorkspace(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	for _, id := range []string{"one", "two"} {
		if e := s.Store.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Policy: map[string]any{"mcp": map[string]any{"view": true, "run": false}}}); e != nil {
			t.Fatal(e)
		}
	}
	rootToken, e := s.Auth.Client(ctx, "mcp-root", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if e != nil {
		t.Fatal(e)
	}
	root, e := s.Auth.Authenticate(ctx, "Bearer "+rootToken)
	if e != nil {
		t.Fatal(e)
	}
	result, e := s.Auth.DelegateMCP(ctx, root, "one")
	if e != nil {
		t.Fatal(e)
	}
	principal, e := s.Auth.Authenticate(ctx, "Bearer "+result["token"].(string))
	if e != nil || !principal.Has("view", "one") || principal.Has("view", "two") || principal.Has("run", "one") {
		t.Fatal(principal, e)
	}
	r := httptest.NewRequest("GET", "/events", nil)
	r.Header.Set("Authorization", "Bearer "+result["token"].(string))
	w := httptest.NewRecorder()
	s.events(w, r)
	if w.Code != 403 {
		t.Fatal("project token received global event stream", w.Code)
	}
}
