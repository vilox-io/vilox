package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func draftRevision(t *testing.T, o *Orchestrator, workspace, caseID string) *int64 {
	t.Helper()
	var draft map[string]any
	revision, err := o.Store.GetInWorkspace(context.Background(), "case_draft", caseID, workspace, &draft)
	if err != nil {
		t.Fatal(err)
	}
	return &revision
}

func TestCaseDraftRevisionCreateAndEdit(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	revision := draftRevision(t, o, "w", caseID)
	if *revision != 1 {
		t.Fatal(*revision)
	}
	for _, bad := range []*int64{nil, new(int64)} {
		if _, err := o.SaveDraft(ctx, "w", caseID, "bad", "case: changed\nsteps: []\n", "flow", nil, nil, bad); err == nil {
			t.Fatal("edit accepted missing revision")
		}
	}
	if _, err := o.SaveDraft(ctx, "w", "", "bad", "case: new\nsteps: []\n", "flow", nil, nil, revision); err == nil {
		t.Fatal("creation accepted a revision")
	}
	saved, err := o.SaveDraft(ctx, "w", caseID, "reviewed", "case: changed\nsteps: []\n", "flow", nil, nil, revision)
	if err != nil || saved["revision"] != int64(2) {
		t.Fatal(saved, err)
	}
	if _, err = o.SaveDraft(ctx, "w", caseID, "lost edit", "case: lost\nsteps: []\n", "flow", nil, nil, revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale writer overwrote draft", err)
	}
	if _, err = o.TryDraft(ctx, "w", caseID, *revision, []string{"android"}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale trial collected new content", err)
	}
	if _, err = o.Freeze(ctx, "w", caseID, "", revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale freeze collected new content", err)
	}
	if _, err = o.ExportDraft(ctx, "w", caseID, *revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale export used new content", err)
	}
}

func TestCaseDraftMissingContextDeclarationsRequiresResave(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	var draft map[string]any
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &draft); err != nil {
		t.Fatal(err)
	}
	delete(draft, "sourceRefs")
	if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
		t.Fatal(err)
	}
	gateway, prompt := localMockPlanner(t, o, plannerOutput(generatedUIFlow, nil))
	revision := *draftRevision(t, o, "w", caseID)
	if _, err := o.PlanDraftWithContext(ctx, "w", "Continue", nil, nil, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway); err == nil || err.Error() != "CASE_CONTEXT_DECLARATIONS_REQUIRED" {
		t.Fatal("missing declarations inferred from old text", err)
	}
	if prompt() != "" {
		t.Fatal("invalid baseline reached planner")
	}
	if _, err := o.SaveDraft(ctx, "w", caseID, "reviewed", "case: reviewed\nrequires: {}\nsteps: []\n", "flow", nil, nil, &revision); err != nil {
		t.Fatal(err)
	}
	var saved collectionDraft
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.SourceRefs == nil || saved.KnowledgeRoots == nil {
		t.Fatal("explicit resave did not publish declarations")
	}
}

func TestTypeScriptDraftFreezeBindsExactCollectionAndStandaloneCollectionSurvives(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	source, err := o.Workers.ExportFlow(ctx, generatedUIFlow, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "screen.vilox.ts")
	if err = os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	definition, err := o.Collect(ctx, "export-workspace", []string{"screen.vilox.ts"}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "Screen", "screen.vilox.ts", "typescript", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID, revision := draft["caseId"].(string), draft["revision"].(int64)
	frozen, err := o.Freeze(ctx, "export-workspace", caseID, definition.DefinitionHash, &revision)
	if err != nil || frozen.DefinitionHash != definition.DefinitionHash {
		t.Fatal("valid TypeScript collection rejected", frozen, err)
	}
	if err = os.WriteFile(path, []byte(strings.ReplaceAll(source, "Open screen", "Changed screen")), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Freeze(ctx, "export-workspace", caseID, definition.DefinitionHash, &revision); err == nil || err.Error() != "DRAFT_COLLECTION_MISMATCH" {
		t.Fatal("stale collection attached to current author source", err)
	}
	standalone, err := o.Freeze(ctx, "export-workspace", "", definition.DefinitionHash, nil)
	if err != nil || standalone.CaseID == caseID || standalone.DefinitionHash != definition.DefinitionHash {
		t.Fatal("immutable collection-only path lost", standalone, err)
	}
	if _, err = o.Freeze(ctx, "export-workspace", "", definition.DefinitionHash, &revision); err == nil {
		t.Fatal("collection-only supplied nonexistent draft revision")
	}
}

func TestTypeScriptDraftCollectionRejectsRealConfigMockAndAssetChanges(t *testing.T) {
	for _, change := range []string{"config", "mock", "asset", "primitive-type"} {
		t.Run(change, func(t *testing.T) {
			ctx := context.Background()
			o, root := flowArchiveFixture(t)
			source, err := o.Workers.ExportFlow(ctx, generatedUIFlow, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(root, "screen.vilox.ts"), []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			config := `export default { feature: 1, assets: ['data.json'], mockScopes: { search: [{ id: 'search-rule', action: 'mock', method: 'GET', host: 'api.example.test', path: '/search', status: 200, body: 'original' }] } };`
			configPath := filepath.Join(root, "vilox.config.ts")
			if err = os.WriteFile(configPath, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(root, "data.json"), []byte(`{"value":"original"}`), 0600); err != nil {
				t.Fatal(err)
			}
			original, err := o.Collect(ctx, "export-workspace", []string{"screen.vilox.ts"}, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			draft, err := o.SaveDraft(ctx, "export-workspace", "", "Screen", "screen.vilox.ts", "typescript", nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "config":
				config = strings.Replace(config, "feature: 1", "feature: 2", 1)
			case "mock":
				config = strings.Replace(config, "body: 'original'", "body: 'changed'", 1)
			case "primitive-type":
				config = strings.Replace(config, "feature: 1", "feature: '1'", 1)
			case "asset":
				if err = os.WriteFile(filepath.Join(root, "data.json"), []byte(`{"value":"changed"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err = os.WriteFile(configPath, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			revision := draft["revision"].(int64)
			if _, err = o.Freeze(ctx, "export-workspace", draft["caseId"].(string), original.DefinitionHash, &revision); err == nil || err.Error() != "DRAFT_COLLECTION_MISMATCH" {
				t.Fatal("changed content bound to original collection", change, err)
			}
			versions, err := o.Store.List(ctx, "case_version", "export-workspace")
			if err != nil || len(versions) != 0 {
				t.Fatal("rejected collection published a version", versions, err)
			}
		})
	}
}

func TestCollectedDefinitionComparisonPreservesUnknownFieldsAndExactNumbers(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	source, err := o.Workers.ExportFlow(ctx, generatedUIFlow, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "screen.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	base, err := o.Collect(ctx, "export-workspace", []string{"screen.vilox.ts"}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(base.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	makeDefinition := func(change string) workersup.Definition {
		t.Helper()
		var payload map[string]any
		if err := contracts.DecodeJSON(raw, &payload); err != nil {
			t.Fatal(err)
		}
		delete(payload, "hash")
		payload["futureTop"] = map[string]any{"sequence": []any{"first", "second"}, "number": json.Number("9007199254740993"), "token": json.Number("1e0")}
		manifest := payload["manifest"].([]any)[0].(map[string]any)
		manifest["futureNested"] = "retained"
		switch change {
		case "removed-field":
			delete(payload, "futureTop")
		case "nested-field":
			manifest["futureNested"] = "changed"
		case "exact-number":
			payload["futureTop"].(map[string]any)["number"] = json.Number("9007199254740992")
		case "number-token":
			payload["futureTop"].(map[string]any)["token"] = json.Number("1.0")
		case "array-order":
			payload["futureTop"].(map[string]any)["sequence"] = []any{"second", "first"}
		}
		prefix, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		complete := append(append([]byte{}, prefix[:len(prefix)-1]...), []byte(`,"hash":"`+workersup.Hash(prefix)+`"}`)...)
		definition := base
		definition.SnapshotPath = filepath.Join(t.TempDir(), "snapshot.json")
		definition.SnapshotHash = workersup.Hash(complete)
		definition.DefinitionHash = workersup.DefinitionIdentity(definition.WorkspaceID, definition.SnapshotHash, definition.Runtime, definition.Config["frozenInstallArtifacts"])
		if err = os.WriteFile(definition.SnapshotPath, complete, 0600); err != nil {
			t.Fatal(err)
		}
		return definition
	}
	original := makeDefinition("")
	if same, err := o.sameCollectedDefinition(ctx, original, makeDefinition("")); err != nil || !same {
		t.Fatal("same complete payload rejected", same, err)
	}
	for _, change := range []string{"removed-field", "nested-field", "exact-number", "number-token", "array-order"} {
		t.Run(change, func(t *testing.T) {
			if same, err := o.sameCollectedDefinition(ctx, original, makeDefinition(change)); err != nil || same {
				t.Fatal("complete snapshot difference was discarded", same, err)
			}
		})
	}
}
