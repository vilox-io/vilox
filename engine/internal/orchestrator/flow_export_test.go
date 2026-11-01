package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const exportedMockSource = `import { test, expect } from '@vilox/test';
const values = {username: "quoted \"名字\"\nsecond line", expected: "你好"};
test('Search export', {requires: {'search-hit':'network', greeting:'ui'}, network:{scope:'search-empty'}}, async context => {
  await context.app.launch();
  await context.ui.byId('username').type(values.username, {replace:false});
  await expect(context.net.request({ruleId:'search-response'}), 'search-hit').toHaveBeenCalled({timeoutMs:10000});
  await expect(context.ui.byId('greeting'), 'greeting').toHaveText(values.expected);
});
`

func flowArchiveFixture(t *testing.T) (*Orchestrator, string) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("Node is required for the actual Worker export/collection check", err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(bootstrap); err != nil {
		t.Fatal("Build the matching Worker before running this integration test", err)
	}
	root := flowArchiveProject(t, filepath.Dir(filepath.Dir(bootstrap)))
	workspace := contracts.Workspace{WorkspaceID: "export-workspace", Root: root, Apps: map[string]string{"android": "example.app"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err = db.Put(context.Background(), "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: db, Workers: &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}}, root
}

func flowArchiveProject(t *testing.T, sdk string) string {
	t.Helper()
	root := t.TempDir()
	module := filepath.Join(root, "node_modules", "@vilox")
	if err := os.MkdirAll(module, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sdk, filepath.Join(module, "test")); err != nil {
		t.Fatal(err)
	}
	return root
}

func readFlowArchive(t *testing.T, exported CaseExportArchive) map[string][]byte {
	t.Helper()
	if exported.FileName != "vilox-case.zip" || exported.ContentType != "application/zip" {
		t.Fatal("archive download metadata missing", exported.FileName, exported.ContentType)
	}
	raw, err := base64.StdEncoding.DecodeString(exported.ArchiveBase64)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, entry := range archive.File {
		if entry.Mode().Perm() != 0600 || entry.Name != filepath.Base(entry.Name) || files[entry.Name] != nil {
			t.Fatal("unsafe or duplicate archive entry", entry.Name)
		}
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name] = body
	}
	if len(files) != 3 || files["case.vilox.ts"] == nil || files["mock-scopes.json"] == nil || files["README.md"] == nil {
		t.Fatal("export archive is not complete", files)
	}
	return files
}

// This executes the existing Worker collector, without a device,
// model or regenerated Worker build. It is author-snapshot acceptance only.
func TestTypeScriptArchiveRecollectsCodeValuesChecksAndMockScopes(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	scopes := proposedScopes()
	existing := map[string]any{"app": map[string]any{"android": map[string]any{"id": "example.app"}}, "run": map[string]any{"retry": map[string]any{"max": 0}}, "mockScopes": map[string]any{"unrelated": []any{map[string]any{"id": "unrelated-pass", "action": "pass", "host": "other.example.test"}}}}
	existingJSON, _ := json.Marshal(existing)
	config := "import {defineConfig} from '@vilox/test';\nexport default defineConfig(" + string(existingJSON) + ");\n"
	if err := os.WriteFile(filepath.Join(root, "vilox.config.ts"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "Search export", exportedMockSource, "typescript", scopes, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID := draft["caseId"].(string)
	original, err := o.CollectSource(ctx, "export-workspace", exportedMockSource, map[string]any{"mockScopes": scopes}, "")
	if err != nil {
		t.Fatal(err)
	}
	exported, err := o.ExportDraft(ctx, "export-workspace", caseID, *draftRevision(t, o, "export-workspace", caseID))
	if err != nil {
		t.Fatal(err)
	}
	files := readFlowArchive(t, exported)
	var rules map[string]any
	if err = json.Unmarshal(files["mock-scopes.json"], &rules); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, rules, scopes)
	if string(files["case.vilox.ts"]) != exportedMockSource || !strings.Contains(string(files["case.vilox.ts"]), `quoted \"名字\"\nsecond line`) || !strings.Contains(string(files["case.vilox.ts"]), "你好") {
		t.Fatal("export changed exact TypeScript or fixed author values")
	}
	unchanged, err := os.ReadFile(filepath.Join(root, "vilox.config.ts"))
	if err != nil || string(unchanged) != config {
		t.Fatal("export modified the author's configuration", err)
	}
	project := flowArchiveProject(t, filepath.Dir(filepath.Dir(o.Workers.Bootstrap)))
	for name, body := range files {
		if err = os.WriteFile(filepath.Join(project, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Execute the actual configuration example in the exported README, with
	// the unchanged project's configuration moved into existingConfig.
	var example []string
	for _, line := range strings.Split(string(files["README.md"]), "\n") {
		if strings.HasPrefix(line, "    ") {
			example = append(example, strings.TrimPrefix(line, "    "))
		} else if len(example) > 0 && line == "" {
			example = append(example, "")
		}
	}
	mergedConfig := strings.Replace(strings.Join(example, "\n"), "// Keep the full existing project configuration here.", "..."+string(existingJSON), 1)
	if err = os.WriteFile(filepath.Join(project, "vilox.config.ts"), []byte(mergedConfig), 0600); err != nil {
		t.Fatal(err)
	}
	recollected, err := o.Workers.Collect(ctx, "export-workspace", project, []string{"case.vilox.ts"}, nil)
	if err != nil {
		t.Fatal("exported README configuration did not collect", err)
	}
	assertSameJSON(t, recollected.Config["mockScopes"], original.Config["mockScopes"])
	assertSameJSON(t, recollected.Config["app"], original.Config["app"])
	if len(original.Manifest) != 1 || len(recollected.Manifest) != 1 || original.Manifest[0].Title != recollected.Manifest[0].Title || !reflect.DeepEqual(original.Manifest[0].Options, recollected.Manifest[0].Options) {
		t.Fatal("export changed frozen required obligations or TypeScript options", original.Manifest, recollected.Manifest)
	}
	assertSameJSON(t, recollected.Manifest[0].Options.Requires, map[string]any{"search-hit": "network", "greeting": "ui"})
	resolved, err := networkRules(ctx, recollected, recollected.Manifest[0])
	if err != nil || len(resolved) != 1 || resolved[0].ID != "search-response" || resolved[0].Body != `{"items":[]}` {
		t.Fatal("recollected Mock scope did not resolve to the actual rules", resolved, err)
	}
}

func TestTypeScriptArchiveIncludesExplicitEmptyMockScopes(t *testing.T) {
	o, _ := flowArchiveFixture(t)
	draft, err := o.SaveDraft(context.Background(), "export-workspace", "", "UI-only", generatedUIFlow, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	exported, err := o.ExportDraft(context.Background(), "export-workspace", draft["caseId"].(string), draft["revision"].(int64))
	if err != nil {
		t.Fatal(err)
	}
	if string(readFlowArchive(t, exported)["mock-scopes.json"]) != "{}\n" {
		t.Fatal("no-Mock export lost its explicit empty scope map")
	}
}

func TestTypeScriptArchiveRejectsInvalidDraftsWithoutPartialDownload(t *testing.T) {
	for _, scenario := range []string{"foreign-workspace", "legacy-flow", "invalid-mock", "invalid-source-type", "missing-source", "detached-iteration"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			o, _ := flowArchiveFixture(t)
			draft, err := o.SaveDraft(ctx, "export-workspace", "", "Export errors", generatedUIFlow, "typescript", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			caseID := draft["caseId"].(string)
			draft["revision"] = int64(2)
			workspace := "export-workspace"
			switch scenario {
			case "foreign-workspace":
				workspace = "another-workspace"
			case "legacy-flow":
				draft["sourceKind"] = "flow"
			case "invalid-mock":
				draft["mockScopes"] = map[string]any{"bad": []any{map[string]any{"id": "bad", "action": "mock", "status": 100}}}
			case "invalid-source-type":
				draft["source"] = map[string]any{"program": "invented"}
			case "missing-source":
				delete(draft, "source")
			case "detached-iteration":
				draft["iteration"] = map[string]any{"state": "unchanged"}
			}
			if err := o.Store.Put(ctx, "case_draft", caseID, "export-workspace", draft); err != nil {
				t.Fatal(err)
			}
			exported, err := o.ExportDraft(ctx, workspace, caseID, 2)
			if err == nil || exported != (CaseExportArchive{}) {
				t.Fatal("invalid export returned a partial download", scenario, err)
			}
			entries, err := os.ReadDir(o.Store.Root)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "flow-export-") {
					t.Fatal("private temporary input survived failed export")
				}
			}
		})
	}
	// Export preserves the reviewed author bytes; it is not collection or a
	// claim that those bytes compile. No Worker is needed to download them.
	o, _ := flowArchiveFixture(t)
	source := "import { test } from '@vilox/test'; test("
	draft, err := o.SaveDraft(context.Background(), "export-workspace", "", "Unfinished author edit", source, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.Workers = nil
	exported, err := o.ExportDraft(context.Background(), "export-workspace", draft["caseId"].(string), 1)
	if err != nil || string(readFlowArchive(t, exported)["case.vilox.ts"]) != source {
		t.Fatal("export recompiled or rewrote the author source", err)
	}
}
