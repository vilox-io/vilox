package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestWorkspaceAuthorFilesReadCurrentBytesWithinRoot(t *testing.T) {
	s, token := testAPI(t)
	root := t.TempDir()
	for name, value := range map[string]string{"a.vilox.ts": "test('one',()=>{})", "b.json": "{}", "secret.env": "private", "vilox.ai.lock": "{\"schemaVersion\":1,\"entries\":[]}"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "cases"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root}); err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, token, "workspace.files", "w", "", map[string]any{"limit": 1})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	raw, _ := json.Marshal(response.Result)
	var page workspaceFilePage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || page.Entries[0].Path != "a.vilox.ts" || page.Next != "a.vilox.ts" {
		t.Fatal(string(raw))
	}
	status, response = request(t, s, token, "workspace.files", "w", "", map[string]any{"after": page.Next})
	raw, _ = json.Marshal(response.Result)
	_ = json.Unmarshal(raw, &page)
	if status != 200 || len(page.Entries) != 3 {
		t.Fatal(status, string(raw))
	}
	status, response = request(t, s, token, "workspace.fileRead", "w", "", map[string]any{"path": "a.vilox.ts"})
	if status != 200 {
		t.Fatal(status, response.Error)
	}
	raw, _ = json.Marshal(response.Result)
	var content workspaceFileContent
	_ = json.Unmarshal(raw, &content)
	if content.Source != "test('one',()=>{})" || content.Hash == "" {
		t.Fatal(string(raw))
	}
	if err := os.WriteFile(filepath.Join(root, "a.vilox.ts"), []byte("test('changed',()=>{})"), 0600); err != nil {
		t.Fatal(err)
	}
	status, response = request(t, s, token, "workspace.fileRead", "w", "", map[string]any{"path": "a.vilox.ts"})
	raw, _ = json.Marshal(response.Result)
	var changed workspaceFileContent
	_ = json.Unmarshal(raw, &changed)
	if status != 200 || changed.Hash == content.Hash || changed.Source == content.Source {
		t.Fatal(status, string(raw))
	}
}

func TestWorkspaceAuthorFilesRejectEscapeAndDoNotMutate(t *testing.T) {
	s, _ := testAPI(t)
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private.json"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "private.json"), filepath.Join(root, "escape.json")); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../private.json", filepath.Join(outside, "private.json"), "escape.json", "secrets.env"} {
		value, err := s.workspaceFiles(context.Background(), contracts.APIRequest{Method: "workspace.fileRead", WorkspaceID: "w", Params: map[string]any{"path": name}})
		if err == nil || value != nil {
			t.Fatal("escaped authoring boundary", name, value, err)
		}
	}
	body, err := os.ReadFile(filepath.Join(outside, "private.json"))
	if err != nil || string(body) != "private" {
		t.Fatal(string(body), err)
	}
}
