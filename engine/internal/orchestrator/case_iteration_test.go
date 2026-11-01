package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaseIterationPreservesIdentityValuesMockObligationsAndOldRun(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	workspace, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(workspace.Root, "search.md")
	if err = os.WriteFile(sourcePath, []byte("search uses GET /search, original implementation"), 0600); err != nil {
		t.Fatal(err)
	}
	originalPlan := generatedMockPlan()
	originalPlan["steps"] = append(originalPlan["steps"].([]any), map[string]any{"operation": "native.action", "params": map[string]any{"action": "type", "selector": map[string]any{"id": "query"}, "text": "fixture query", "replace": true}})
	originalSource := generatedPlanSource("Search empty result", originalPlan)
	gateway, _ := localMockPlanner(t, o, plannerOutput(originalPlan, proposedScopes()))
	original, err := o.PlanDraftWithContext(ctx, "w", "Search empty results", map[string]any{"empty": "No results"}, nil, "Search → Submit", []string{"search.md"}, nil, gateway)
	if err != nil {
		t.Fatal(err)
	}
	draft := original.(map[string]any)
	caseID := draft["caseId"].(string)
	draft, err = o.SaveDraft(ctx, "w", caseID, draft["title"].(string), originalSource, "typescript", nil, draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	originalRevision := draft["revision"].(int64)
	version, err := o.Freeze(ctx, "w", caseID, "", &originalRevision, "")
	if err != nil {
		t.Fatal(err)
	}
	oldRun, err := o.TryDraft(ctx, "w", caseID, originalRevision, []string{"android"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	oldRun = waitVerificationRun(t, o, oldRun.RunID)
	var frozenBefore, reportBefore map[string]any
	if _, err = o.Store.Get(ctx, "case_version", caseID+":1", &frozenBefore); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Store.Get(ctx, "report", oldRun.RunID, &reportBefore); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(sourcePath, []byte("search now returns an optional hint field, updated implementation"), 0600); err != nil {
		t.Fatal(err)
	}
	updatedPlan, _ := iterationObject(originalPlan)
	updatedPlan["options"].(map[string]any)["requires"].(map[string]any)["hint"] = "ui"
	updatedPlan["steps"] = append(updatedPlan["steps"].([]any), map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "hint", "selector": map[string]any{"id": "hint"}, "matcher": "text", "expected": "Search again"}})
	scopes := proposedScopes()
	scopes["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":[],"hint":"Search again"}`
	scopes["new-scope"] = []any{map[string]any{"id": "new-rule", "action": "pass", "host": "api.example.test", "path": "/hints"}}
	gateway, prompt := localMockPlanner(t, o, plannerOutput(updatedPlan, scopes))
	result, err := o.SubmitVerification(ctx, "w", "Add the hint requirement", map[string]any{"hint": "Search again"}, "", "", nil, "", nil, nil, false, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: originalRevision}, gateway, "")
	if err != nil {
		t.Fatal(err)
	}
	revised := result["draft"].(map[string]any)
	if revised["caseId"] != caseID || revised["revision"] != originalRevision+1 {
		t.Fatal("iteration forked or used wrong revision", revised)
	}
	if _, present := revised["inputs"]; present {
		t.Fatal("legacy input expansion returned", revised)
	}
	if !strings.Contains(revised["source"].(string), `.type("fixture query",`) {
		t.Fatal("fixed author value was lost in continuation", revised)
	}
	assertSameJSON(t, revised["expected"], map[string]any{"empty": "No results", "hint": "Search again"})
	assertSameJSON(t, revised["mockScopes"], scopes)
	if revised["userPath"] != "Search → Submit" || revised["contextDigest"] == draft["contextDigest"] {
		t.Fatal("lost path or reused stale code snapshot", revised)
	}
	for _, want := range []string{"baseDraft", "original implementation", "updated implementation", "search-hit", "empty-state", "query"} {
		if !strings.Contains(prompt(), want) {
			t.Fatal("missing baseline/fresh context", want)
		}
	}
	latest := revised["revision"].(int64)
	nextVersion, err := o.Freeze(ctx, "w", caseID, "", &latest, "")
	if err != nil {
		t.Fatal(err)
	}
	if nextVersion.CaseID != version.CaseID || nextVersion.Version != 2 || nextVersion.DefinitionHash == version.DefinitionHash {
		t.Fatal("did not publish next version", version, nextVersion)
	}
	var definition workersup.Definition
	if _, err = o.Store.Get(ctx, "definition", nextVersion.DefinitionHash, &definition); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, definition.Config["mockScopes"], scopes)
	var frozenAfter, reportAfter map[string]any
	if _, err = o.Store.Get(ctx, "case_version", caseID+":1", &frozenAfter); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Store.Get(ctx, "report", oldRun.RunID, &reportAfter); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, frozenAfter, frozenBefore)
	assertSameJSON(t, reportAfter, reportBefore)
	current, err := o.Status(ctx, "w", oldRun.RunID)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, current, oldRun)
	drafts, _ := o.Store.List(ctx, "case_draft", "w")
	if len(drafts) != 2 {
		t.Fatal("iteration created an extra case", len(drafts))
	}
}

func TestCaseIterationConcurrentEditDoesNotOverwriteOrAttachMetadata(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	revision := *draftRevision(t, o, "w", caseID)
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-release
		content, _ := json.Marshal(plannerOutput(generatedUIPlan(), nil))
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	}))
	defer server.Close()
	gateway := model.New(o.Store, o.Evidence)
	_, err := configureModelConnection(ctx, gateway, "w", model.Config{ConnectionID: "generate", Protocol: "chat-completions", Provider: "local", Endpoint: server.URL, Model: "protocol-fixture"}, "generate")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := o.SubmitVerification(ctx, "w", "Add scenario", nil, "", "", nil, "", nil, nil, false, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway, "")
		done <- err
	}()
	<-entered
	saved, err := o.SaveDraft(ctx, "w", caseID, "human edit", generatedUIFlow+"\n// human edit\n", "typescript", nil, &revision)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err = <-done; !errors.Is(err, store.ErrConflict) {
		t.Fatal("planner overwrote a concurrent editor", err)
	}
	var after map[string]any
	actual, err := o.Store.GetInWorkspace(ctx, "case_draft", caseID, "w", &after)
	if err != nil || actual != revision+1 {
		t.Fatal(actual, err)
	}
	assertSameJSON(t, after, saved)
	if after["contextDigest"] != nil || after["publicExplanation"] != nil {
		t.Fatal("failed planner attached metadata to human edit", after)
	}
	requests, _ := o.Store.List(ctx, "verification_request", "w")
	if len(requests) != 1 {
		t.Fatal(len(requests))
	}
	var request map[string]any
	_ = json.Unmarshal(requests[0], &request)
	if request["state"] != "failed" || request["runId"] != nil {
		t.Fatal("conflict created a run", request)
	}
}

func TestCaseIterationRejectsForeignStaleLegacySourceAndMockConflict(t *testing.T) {
	for _, scenario := range []string{"foreign", "stale", "legacy-flow", "explicit-mock-conflict"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			o, _ := verificationFixture(t)
			draft, err := o.SaveDraft(ctx, "w", "", "base", generatedMockFlow, "typescript", proposedScopes(), nil)
			if err != nil {
				t.Fatal(err)
			}
			caseID := draft["caseId"].(string)
			revision := draft["revision"].(int64)
			if scenario == "legacy-flow" {
				draft["sourceKind"], draft["revision"] = "flow", int64(2)
				if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
					t.Fatal(err)
				}
				revision = 2
			}
			scopes := proposedScopes()
			var supplied map[string]any
			if scenario == "explicit-mock-conflict" {
				supplied = proposedScopes()
				scopes["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":["changed"]}`
			}
			gateway, prompt := localMockPlanner(t, o, plannerOutput(generatedMockPlan(), scopes))
			workspace := "w"
			if scenario == "foreign" {
				workspace = "another"
			}
			if scenario == "stale" {
				revision++
			}
			_, err = o.PlanDraftWithContext(ctx, workspace, "Continue scenario", nil, supplied, "", nil, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway)
			if err == nil {
				t.Fatal("invalid baseline proposal accepted", scenario)
			}
			if scenario == "foreign" || scenario == "stale" || scenario == "legacy-flow" {
				if prompt() != "" {
					t.Fatal("invalid baseline reached model")
				}
			}
			var after map[string]any
			if _, err = o.Store.Get(ctx, "case_draft", caseID, &after); err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, after, draft)
		})
	}
}

func TestDraftTryAndFreezeRejectRevisionChangeInAdmissionTransaction(t *testing.T) {
	for _, operation := range []string{"try", "freeze"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			o, caseID := verificationFixture(t)
			revision := draftRevision(t, o, "w", caseID)
			kind := "run"
			if operation == "freeze" {
				kind = "case_version"
			}
			_, err := o.Store.DB.Exec(`CREATE TRIGGER revise_reviewed_draft AFTER INSERT ON docs WHEN NEW.kind='` + kind + `' BEGIN UPDATE docs SET revision=revision+1 WHERE kind='case_draft'; END`)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "try" {
				_, err = o.TryDraft(ctx, "w", caseID, *revision, []string{"android"}, nil, "")
			} else {
				_, err = o.Freeze(ctx, "w", caseID, "", revision, "")
			}
			if !errors.Is(err, store.ErrConflict) {
				t.Fatal("admitted changed revision", err)
			}
			rows, e := o.Store.List(ctx, kind, "w")
			if e != nil || len(rows) != 0 {
				t.Fatal("partial admission survived", len(rows), e)
			}
			if got := *draftRevision(t, o, "w", caseID); got != *revision {
				t.Fatal("failed transaction changed draft", got, *revision)
			}
		})
	}
}
