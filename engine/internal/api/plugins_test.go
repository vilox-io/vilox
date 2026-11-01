package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

func testingPackage(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "example-tests", Name: "Example", Version: version, Kind: "testing", Description: "Generic business assets", Templates: []extensions.Template{{ID: "screen", Title: "Screen", Source: "screen.vilox.ts", SourceKind: "typescript"}}, Assets: []extensions.Asset{{ID: "fixture", Name: "Fixture", Kind: "fixture", Path: "fixture.json"}}}
	data, _ := json.Marshal(manifest)
	for path, body := range map[string][]byte{"vilox-plugin.json": data, "screen.vilox.ts": []byte("import { expect, test } from '@vilox/test';\nconst expected = 'Quoted result';\ntest('Screen', { requires: { screen: 'ui' } }, async context => { await context.app.launch(); await expect(context.ui.locator({id:'title'}), 'screen').toHaveText(expected); });\n"), "fixture.json": []byte(`{"id":"9007199254740993","routeMap":"business payload"}`)} {
		if err := os.WriteFile(filepath.Join(dir, path), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPluginTemplateAndEditedAssetsAreProjectOwned(t *testing.T) {
	s, token := mockDraftAPI(t)
	ctx := context.Background()
	m := extensions.Manager{Root: s.Store.Root}
	p, err := m.Install(ctx, testingPackage(t, "0.1.0"), contracts.CommandNamespaces())
	if err != nil {
		t.Fatal(err)
	}
	_, response := revisionRequest(t, s, token, "plugin.createCase", map[string]any{"id": p.ID, "version": p.Version, "template": "screen"})
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	draft := response.Result.(map[string]any)
	originalSource, err := os.ReadFile(filepath.Join(p.Directory, "screen.vilox.ts"))
	if err != nil || draft["source"] != string(originalSource) || draft["sourceKind"] != "typescript" {
		t.Fatal("template TypeScript source was changed", draft, err)
	}
	if err := contracts.Validate("CaseDraft", draft); err != nil {
		t.Fatal(err)
	}
	_, rejected := revisionRequest(t, s, token, "plugin.createCase", map[string]any{"id": p.ID, "version": p.Version, "template": "screen", "inputs": map[string]string{"text": "retired"}})
	if rejected.Error.Code != "INVALID_METHOD_PARAMETERS" {
		t.Fatal("retired Inputs accepted", rejected)
	}
	copyRequest := map[string]any{"id": p.ID, "version": p.Version, "asset": "fixture", "target": "fixtures/edited.json", "content": `{"id":"9007199254740993","edited":true}`}
	_, response = revisionRequest(t, s, token, "plugin.copyAsset", copyRequest)
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	_, again := revisionRequest(t, s, token, "plugin.copyAsset", copyRequest)
	if again.Error.Code == "" {
		t.Fatal("user file silently overwritten")
	}
	workspace, err := s.workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(p.Directory, "fixture.json"))
	if err != nil || !strings.Contains(string(original), "routeMap") {
		t.Fatal("plugin original modified", err)
	}
	if err = m.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(workspace.Root, "fixtures/edited.json")); err != nil || string(body) != copyRequest["content"] {
		t.Fatal("project asset lost on uninstall", err)
	}
	if _, err = s.Orchestrator.Drafts(ctx, "w"); err != nil {
		t.Fatal("project cases lost on uninstall", err)
	}
}

func TestPluginVersionChangeAndSourceContextAreRejectedAtTheirBoundary(t *testing.T) {
	s, token := mockDraftAPI(t)
	ctx := context.Background()
	m := extensions.Manager{Root: s.Store.Root}
	_, err := m.Install(ctx, testingPackage(t, "0.1.0"), contracts.CommandNamespaces())
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Install(ctx, testingPackage(t, "0.0.3"), contracts.CommandNamespaces())
	if err != nil {
		t.Fatal(err)
	}
	_, response := revisionRequest(t, s, token, "plugin.readAsset", map[string]any{"id": "example-tests", "version": "0.1.0", "asset": "fixture"})
	if response.Error.Code != "PLUGIN_VERSION_CHANGED" {
		t.Fatal("stale preview read replacement bytes", response)
	}
	for _, field := range []string{"sourceRefs", "knowledgeRoots"} {
		_, response = revisionRequest(t, s, token, "verification.submit", map[string]any{"goal": "Search", "execute": false, field: []string{".knowledge"}})
		if response.Error.Code != "INVALID_METHOD_PARAMETERS" {
			t.Fatal("retired source context entered Test", field, response)
		}
	}
}
