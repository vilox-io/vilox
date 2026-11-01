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
		if _, err := o.SaveDraft(ctx, "w", caseID, "bad", generatedUIFlow+"\n// changed author revision\n", "typescript", nil, bad); err == nil {
			t.Fatal("edit accepted missing revision")
		}
	}
	if _, err := o.SaveDraft(ctx, "w", "", "bad", generatedUIFlow, "typescript", nil, revision); err == nil {
		t.Fatal("creation accepted a revision")
	}
	saved, err := o.SaveDraft(ctx, "w", caseID, "reviewed", generatedUIFlow+"\n// changed author revision\n", "typescript", nil, revision)
	if err != nil || saved["revision"] != int64(2) {
		t.Fatal(saved, err)
	}
	if _, err = o.SaveDraft(ctx, "w", caseID, "lost edit", generatedUIFlow+"\n// stale writer\n", "typescript", nil, revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale writer overwrote draft", err)
	}
	if _, err = o.TryDraft(ctx, "w", caseID, *revision, []string{"android"}, nil, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale trial collected new content", err)
	}
	if _, err = o.Freeze(ctx, "w", caseID, "", revision, ""); !errors.Is(err, store.ErrConflict) {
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
	delete(draft, "documentRefs")
	if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
		t.Fatal(err)
	}
	gateway, prompt := localMockPlanner(t, o, plannerOutput(generatedUIPlan(), nil))
	revision := *draftRevision(t, o, "w", caseID)
	if _, err := o.PlanDraftWithContext(ctx, "w", "Continue", nil, nil, "", nil, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway); err == nil || err.Error() != "CASE_CONTEXT_DECLARATIONS_REQUIRED" {
		t.Fatal("missing declarations inferred from old text", err)
	}
	if prompt() != "" {
		t.Fatal("invalid baseline reached planner")
	}
	if _, err := o.SaveDraft(ctx, "w", caseID, "reviewed", generatedUIFlow, "typescript", nil, &revision); err != nil {
		t.Fatal(err)
	}
	var saved collectionDraft
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.DocumentRefs == nil {
		t.Fatal("explicit resave did not publish declarations")
	}
}

func TestTypeScriptDraftFreezeBindsExactSourceAndStandaloneCollectionSurvives(t *testing.T) {
	ctx := context.Background()
	o, _ := flowArchiveFixture(t)
	source := generatedUIFlow
	definition, err := o.CollectSource(ctx, "export-workspace", source, map[string]any{"mockScopes": map[string]any{}}, "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "Screen", source, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID, revision := draft["caseId"].(string), draft["revision"].(int64)
	if _, err = o.Freeze(ctx, "export-workspace", caseID, definition.DefinitionHash, &revision, ""); err == nil || err.Error() != "DRAFT_COLLECTION_NOT_ALLOWED" {
		t.Fatal("an external collection bypassed the exact draft source owner", err)
	}
	frozen, err := o.Freeze(ctx, "export-workspace", caseID, "", &revision, "")
	if err != nil || frozen.DefinitionHash != definition.DefinitionHash {
		t.Fatal("valid exact source rejected", frozen, err)
	}
	updated, err := o.SaveDraft(ctx, "export-workspace", caseID, "Changed screen", strings.ReplaceAll(source, "Open screen", "Changed screen"), "typescript", nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Freeze(ctx, "export-workspace", caseID, "", &revision, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale source revision frozen", err)
	}
	latest := updated["revision"].(int64)
	next, err := o.Freeze(ctx, "export-workspace", caseID, "", &latest, "")
	if err != nil || next.DefinitionHash == definition.DefinitionHash {
		t.Fatal("source change reused stale collection", next, err)
	}
	standalone, err := o.Freeze(ctx, "export-workspace", "", definition.DefinitionHash, nil, "")
	if err != nil || standalone.CaseID == caseID || standalone.DefinitionHash != definition.DefinitionHash {
		t.Fatal("immutable collection-only path lost", standalone, err)
	}
	if _, err = o.Freeze(ctx, "export-workspace", "", definition.DefinitionHash, &revision, ""); err == nil {
		t.Fatal("collection-only supplied nonexistent draft revision")
	}
}

func TestTypeScriptDraftCollectionCannotBorrowStaleConfigMockOrAssetClosure(t *testing.T) {
	for _, change := range []string{"config", "mock", "asset", "primitive-type"} {
		t.Run(change, func(t *testing.T) {
			ctx := context.Background()
			o, root := flowArchiveFixture(t)
			source := generatedUIFlow
			config := `export default {feature:1, assets:['data.json'],mockScopes:{search:[{id:'search-rule',action:'mock',method:'GET',host:'api.example.test',path:'/search',status:200,body:'original'}]}};`
			configPath := filepath.Join(root, "vilox.config.ts")
			if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "data.json"), []byte(`{"value":"original"}`), 0600); err != nil {
				t.Fatal(err)
			}
			original, err := o.CollectSource(ctx, "export-workspace", source, map[string]any{"mockScopes": map[string]any{}}, "")
			if err != nil {
				t.Fatal(err)
			}
			draft, err := o.SaveDraft(ctx, "export-workspace", "", "Screen", source, "typescript", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "config":
				config = strings.Replace(config, "feature:1", "feature:2", 1)
			case "mock":
				config = strings.Replace(config, "body:'original'", "body:'changed'", 1)
			case "primitive-type":
				config = strings.Replace(config, "feature:1", "feature:'1'", 1)
			case "asset":
				if err := os.WriteFile(filepath.Join(root, "data.json"), []byte(`{"value":"changed"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			revision := draft["revision"].(int64)
			if _, err = o.Freeze(ctx, "export-workspace", draft["caseId"].(string), original.DefinitionHash, &revision, ""); err == nil || err.Error() != "DRAFT_COLLECTION_NOT_ALLOWED" {
				t.Fatal("stale external closure attached to draft", change, err)
			}
			versions, err := o.Store.List(ctx, "case_version", "export-workspace")
			if err != nil || len(versions) != 0 {
				t.Fatal("rejected collection published version", versions, err)
			}
			frozen, err := o.Freeze(ctx, "export-workspace", draft["caseId"].(string), "", &revision, "")
			if err != nil || frozen.DefinitionHash == original.DefinitionHash {
				t.Fatal("fresh source collection lost changed dependency", change, frozen, err)
			}
			var definition workersup.Definition
			if _, err := o.Store.Get(ctx, "definition", frozen.DefinitionHash, &definition); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "config":
				if !sameVerificationSnapshot(definition.Config["feature"], 2) {
					t.Fatal("changed config was not frozen", definition.Config)
				}
			case "primitive-type":
				if definition.Config["feature"] != "1" {
					t.Fatal("config primitive type was erased", definition.Config)
				}
			case "mock":
				if definition.Config["mockScopes"].(map[string]any)["search"].([]any)[0].(map[string]any)["body"] != "changed" {
					t.Fatal("changed business Mock was not frozen", definition.Config)
				}
			case "asset":
				raw, err := os.ReadFile(definition.SnapshotPath)
				if err != nil {
					t.Fatal(err)
				}
				snapshot, err := workersup.VerifySnapshot(raw)
				if err != nil {
					t.Fatal(err)
				}
				if snapshot.Assets["data.json"].Hash != workersup.Hash([]byte(`{"value":"changed"}`)) {
					t.Fatal("changed asset was not in frozen closure", snapshot.Assets)
				}
			}
		})
	}
}

func TestCollectedDefinitionComparisonPreservesPayloadFieldsAndNumberTokens(t *testing.T) {
	ctx := context.Background()
	o, _ := flowArchiveFixture(t)
	base, err := o.CollectSource(ctx, "export-workspace", generatedUIFlow, nil, "")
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
		payload["futureTop"] = map[string]any{"sequence": []any{"first", "second"}, "number": "9007199254740993", "token": json.Number("1e0")}
		manifest := payload["manifest"].([]any)[0].(map[string]any)
		manifest["futureNested"] = "retained"
		switch change {
		case "removed-field":
			delete(payload, "futureTop")
		case "nested-field":
			manifest["futureNested"] = "changed"
		case "exact-number":
			payload["futureTop"].(map[string]any)["number"] = "9007199254740992"
		case "number-token":
			payload["futureTop"].(map[string]any)["token"] = json.Number("1.0")
		case "array-order":
			payload["futureTop"].(map[string]any)["sequence"] = []any{"second", "first"}
		}
		prefix, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		valueHash, hashErr := workersup.SnapshotHash(prefix)
		if hashErr != nil {
			t.Fatal(hashErr)
		}
		payload["hash"] = valueHash
		complete, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		definition := base
		definition.SnapshotPath = filepath.Join(t.TempDir(), "snapshot.json")
		definition.SnapshotHash = workersup.Hash(complete)
		definition.DefinitionHash = workersup.DefinitionIdentity(definition.WorkspaceID, definition.SnapshotHash, definition.Config["frozenInstallArtifacts"])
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
