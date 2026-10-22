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

func TestCaseIterationPreservesIdentityInputsMockObligationsAndOldRun(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	workspace, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(workspace.Root, "search.ts")
	if err = os.WriteFile(sourcePath, []byte("search uses GET /search, original implementation"), 0600); err != nil {
		t.Fatal(err)
	}
	originalFlow := strings.Replace(generatedMockFlow, "steps:", "inputs: {query: string}\nsteps:", 1)
	gateway, _ := localMockPlanner(t, o, plannerOutput(originalFlow, proposedScopes()))
	original, err := o.PlanDraftWithContext(ctx, "w", "Search empty results", map[string]any{"empty": "No results"}, nil, "Search → Submit", []string{"search.ts"}, nil, nil, nil, gateway)
	if err != nil {
		t.Fatal(err)
	}
	draft := original.(map[string]any)
	caseID := draft["caseId"].(string)
	draft, err = o.SaveDraft(ctx, "w", caseID, draft["title"].(string), originalFlow, "flow", map[string]string{"query": ""}, nil, draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	originalRevision := draft["revision"].(int64)
	version, err := o.Freeze(ctx, "w", caseID, "", &originalRevision)
	if err != nil {
		t.Fatal(err)
	}
	oldRun, err := o.TryDraft(ctx, "w", caseID, originalRevision, []string{"android"})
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
	updatedFlow := strings.Replace(originalFlow, "  empty-state: ui", "  empty-state: ui\n  hint: ui", 1) + "  - check: {id: hint, ui: {id: hint, text: {equals: Search again}}}\n"
	scopes := proposedScopes()
	scopes["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":[],"hint":"Search again"}`
	scopes["new-scope"] = []any{map[string]any{"id": "new-rule", "action": "pass", "host": "api.example.test", "path": "/hints"}}
	gateway, prompt := localMockPlanner(t, o, plannerOutput(updatedFlow, scopes))
	result, err := o.SubmitVerification(ctx, "w", "Add the hint requirement", map[string]any{"hint": "Search again"}, "", "", nil, nil, "", nil, nil, nil, false, false, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: originalRevision}, gateway)
	if err != nil {
		t.Fatal(err)
	}
	revised := result["draft"].(map[string]any)
	if revised["caseId"] != caseID || revised["revision"] != originalRevision+1 {
		t.Fatal("iteration forked or used wrong revision", revised)
	}
	assertSameJSON(t, revised["inputs"], map[string]string{"query": ""})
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
	nextVersion, err := o.Freeze(ctx, "w", caseID, "", &latest)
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
		content, _ := json.Marshal(plannerOutput("case: planner\nrequires: {}\nsteps: []\n", nil))
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	}))
	defer server.Close()
	gateway := model.New(o.Store, o.Privacy, o.Evidence)
	_, err := gateway.Configure(ctx, "w", map[string]any{"role": "planner", "provider": "local", "endpoint": server.URL, "model": "protocol-fixture", "budget": map[string]any{"maxSteps": 2, "maxTokens": 200000, "maxWallMs": 10000, "maxOutputTokens": 4096}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := o.SubmitVerification(ctx, "w", "Add scenario", nil, "", "", nil, nil, "", nil, nil, nil, false, false, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway)
		done <- err
	}()
	<-entered
	saved, err := o.SaveDraft(ctx, "w", caseID, "human edit", "case: Human edit\nsteps: []\n", "flow", map[string]string{"exact": "kept"}, nil, &revision)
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

func TestCaseIterationRejectsForeignStaleTypeScriptAndMockConflict(t *testing.T) {
	for _, scenario := range []string{"foreign", "stale", "typescript", "explicit-mock-conflict"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			o, _ := verificationFixture(t)
			source := strings.Replace(generatedMockFlow, "steps:", "inputs: {query: string}\nsteps:", 1)
			kind := "flow"
			if scenario == "typescript" {
				kind = "typescript"
				source = "search.vilox.ts"
			}
			draft, err := o.SaveDraft(ctx, "w", "", "base", source, kind, map[string]string{"query": "q"}, proposedScopes(), nil)
			if err != nil {
				t.Fatal(err)
			}
			caseID := draft["caseId"].(string)
			revision := draft["revision"].(int64)
			outputSource := source
			scopes := proposedScopes()
			var supplied map[string]any
			if scenario == "explicit-mock-conflict" {
				supplied = proposedScopes()
				scopes["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":["changed"]}`
			}
			gateway, prompt := localMockPlanner(t, o, plannerOutput(outputSource, scopes))
			workspace := "w"
			if scenario == "foreign" {
				workspace = "another"
			}
			if scenario == "stale" {
				revision++
			}
			_, err = o.PlanDraftWithContext(ctx, workspace, "Continue scenario", nil, supplied, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway)
			if err == nil {
				t.Fatal("invalid baseline proposal accepted", scenario)
			}
			if scenario == "foreign" || scenario == "stale" || scenario == "typescript" {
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
				_, err = o.TryDraft(ctx, "w", caseID, *revision, []string{"android"})
			} else {
				_, err = o.Freeze(ctx, "w", caseID, "", revision)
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
