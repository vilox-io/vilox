package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func revisionRequest(t *testing.T, s *Server, token, method string, params map[string]any) (int, contracts.APIResponse) {
	t.Helper()
	return request(t, s, token, method, "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.TrimPrefix(store.ID("request"), "request_")), params)
}
func TestCaseRevisionAPIRejectsMissingAndStaleRevisionAndListsCurrent(t *testing.T) {
	s, token := mockDraftAPI(t)
	create := map[string]any{"title": "Original", "source": "import {test} from '@vilox/test';test(\"Original\",{requires:{}},async context=>{await context.app.launch()});", "sourceKind": "typescript"}
	_, saved := revisionRequest(t, s, token, "case.save", create)
	if saved.Error.Code != "" {
		t.Fatal(saved.Error)
	}
	draft := saved.Result.(map[string]any)
	caseID := draft["caseId"].(string)
	if err := contracts.Validate("CaseDraft", draft); err != nil {
		t.Fatal(err)
	}
	edits := map[string]any{"caseId": caseID, "title": "Edit", "source": "import {test} from '@vilox/test';test(\"Edit\",{requires:{}},async context=>{await context.app.launch()});", "sourceKind": "typescript"}
	_, rejected := revisionRequest(t, s, token, "case.save", edits)
	if rejected.Error.Code != "INVALID_METHOD_PARAMETERS" {
		t.Fatal("missing revision accepted", rejected)
	}
	edits["expectedRevision"] = draft["revision"]
	_, updated := revisionRequest(t, s, token, "case.save", edits)
	if updated.Error.Code != "" {
		t.Fatal(updated.Error)
	}
	if updated.Result.(map[string]any)["revision"] != float64(2) {
		t.Fatal(updated.Result)
	}
	_, rejected = revisionRequest(t, s, token, "case.save", edits)
	if rejected.Error.Code != "REVISION_CONFLICT" {
		t.Fatal("stale write accepted", rejected)
	}
	for _, method := range []string{"case.freeze", "case.tryDraft", "case.exportTS"} {
		params := map[string]any{"caseId": caseID}
		if method == "case.tryDraft" {
			params["deviceIds"] = []string{"android"}
		}
		_, rejected = revisionRequest(t, s, token, method, params)
		if rejected.Error.Code != "INVALID_METHOD_PARAMETERS" {
			t.Fatal(method, "missing revision", rejected)
		}
		params["expectedRevision"] = draft["revision"]
		_, rejected = revisionRequest(t, s, token, method, params)
		if rejected.Error.Code != "REVISION_CONFLICT" {
			t.Fatal(method, "stale revision", rejected)
		}
	}
	_, listed := revisionRequest(t, s, token, "case.list", map[string]any{})
	if listed.Error.Code != "" {
		t.Fatal(listed.Error)
	}
	drafts := listed.Result.(map[string]any)["drafts"].([]any)
	if len(drafts) != 1 {
		t.Fatal(drafts)
	}
	jsonEqual(t, drafts[0], updated.Result)
	create["expectedRevision"] = 1
	_, rejected = revisionRequest(t, s, token, "case.save", create)
	if rejected.Error.Code != "INVALID_METHOD_PARAMETERS" {
		t.Fatal("creation received revision", rejected)
	}
}
func TestVerificationContinuationAPIPreservesOmittedContextAndClearsExplicitArrays(t *testing.T) {
	s, token := mockDraftAPI(t)
	ctx := context.Background()
	workspace, err := s.Orchestrator.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(workspace.Root, "knowledge"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{"feature.md": "original code", "knowledge/requirement.md": "original requirement"} {
		if err = os.WriteFile(filepath.Join(workspace.Root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var prompts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		prompts = append(prompts, string(raw))
		content, _ := json.Marshal(map[string]any{"title": "UI requirement", "plan": map[string]any{"options": map[string]any{"requires": map[string]any{"screen": "ui"}}, "setup": []any{}, "cleanup": []any{}, "steps": []any{
			map[string]any{"operation": "launch", "params": map[string]any{}}, map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "screen", "selector": map[string]any{"id": "title"}, "matcher": "text", "expected": "Search"}},
		}}, "publicExplanation": "Reviewable proposal; no device validation."})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	}))
	defer server.Close()
	s.Model = model.New(s.Store, s.Evidence)
	if _, err = s.Model.Configure(ctx, "w", map[string]any{"expectedRevision": 0, "connections": []model.Config{{WorkspaceID: "w", ConnectionID: "generation", Provider: "local", Protocol: "chat-completions", Endpoint: server.URL, Model: "protocol-fixture", APIKey: ""}}, "bindings": map[string]string{"generate": "generation"}}); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"goal": "Create search requirement", "execute": false, "documentRefs": []string{"feature.md", "knowledge/requirement.md"}}
	_, created := revisionRequest(t, s, token, "verification.submit", params)
	if created.Error.Code != "" {
		t.Fatal(created.Error)
	}
	first := created.Result.(map[string]any)["draft"].(map[string]any)
	if err = contracts.Validate("CaseDraft", first); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspace.Root, "feature.md"), []byte("updated code"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspace.Root, "knowledge/new.md"), []byte("new explicit root document"), 0600); err != nil {
		t.Fatal(err)
	}
	_, continued := revisionRequest(t, s, token, "verification.submit", map[string]any{"goal": "Add scenario", "execute": false, "baseCase": map[string]any{"caseId": first["caseId"], "revision": first["revision"]}})
	if continued.Error.Code != "" {
		t.Fatal(continued.Error)
	}
	second := continued.Result.(map[string]any)["draft"].(map[string]any)
	if second["caseId"] != first["caseId"] || second["revision"] != float64(2) {
		t.Fatal(second)
	}
	jsonEqual(t, second["documentRefs"], []string{"feature.md", "knowledge/requirement.md"})

	if !strings.Contains(prompts[1], "updated code") || strings.Contains(prompts[1], "new explicit root document") {
		t.Fatal("omitted context silently dropped original declarations")
	}
	_, cleared := revisionRequest(t, s, token, "verification.submit", map[string]any{"goal": "Use default context", "execute": false, "baseCase": map[string]any{"caseId": second["caseId"], "revision": second["revision"]}, "documentRefs": []string{}})
	if cleared.Error.Code != "" {
		t.Fatal(cleared.Error)
	}
	third := cleared.Result.(map[string]any)["draft"].(map[string]any)
	jsonEqual(t, third["documentRefs"], []string{})

	var refs []any
	refs, _ = third["contextRefs"].([]any)
	if len(refs) != 0 {
		t.Fatal("explicit empty arrays retained original context", third)
	}
	for _, bad := range []map[string]any{
		{"baseCase": map[string]any{"caseId": first["caseId"], "revision": 1}, "execute": false},
		{"goal": "Continue", "baseCase": map[string]any{"caseId": first["caseId"], "revision": 3}, "caseId": first["caseId"], "execute": false},
		{"goal": "Continue", "baseCase": map[string]any{"caseId": first["caseId"], "revision": 3}, "definitionHash": "frozen", "execute": false},
	} {
		_, rejected := revisionRequest(t, s, token, "verification.submit", bad)
		if rejected.Error.Code != "INVALID_METHOD_PARAMETERS" {
			t.Fatal("ambiguous continuation accepted", rejected)
		}
	}
}
