package orchestrator

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func failedAuthorTriageFixture(t *testing.T, evidenceComplete bool) (*Orchestrator, contracts.Workspace, contracts.Run, contracts.Attempt, string) {
	t.Helper()
	o, workspace, attempt, _ := liveAgentFixture(t)
	source := `import {test,op} from '@vilox/test';
// FROZEN_AUTHOR_ORACLE
 test('original expectation',{requires:{shown:'ui'}},async ctx=>{const original=await ctx.app.getByTestId('login').textContent({timeoutMs:0});if(original!=='登录')throw Error('native read contract changed');await op('check.ui',{obligationId:'shown',selector:{id:'greeting'},matcher:'text',expected:'AUTHORED_ORACLE_9007199254740993🙂'})});`
	definition := collectGoalTestSource(t, o, workspace.WorkspaceID, source)
	socketRoot, err := os.MkdirTemp("/tmp", "vl-triage-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(socketRoot) })
	socket := filepath.Join(socketRoot, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request contracts.APIRequest
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&request); err != nil {
			t.Error(err)
			return
		}
		id := getString(request.Params, "attemptId")
		value, err := o.Op(r.Context(), authz.Principal{Kind: "worker", AttemptID: id, Scopes: []string{"attempt"}, Workspaces: []string{workspace.WorkspaceID}}, workspace.WorkspaceID, id, getString(request.Params, "operation"), object(request.Params, "params"))
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error()}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": value})
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	o.Workers.Socket = socket
	attempt.TestID, attempt.DefinitionHash = definition.Manifest[0].TestID, definition.DefinitionHash
	attempt.Checks = []contracts.CheckResult{{ObligationID: "shown", Required: true, Source: "ui", SourceStrength: "platform-tree", Method: "deterministic", Status: "not_run", EvidenceRefs: []string{}}}
	run := contracts.Run{RunID: attempt.RunID, WorkspaceID: workspace.WorkspaceID, DefinitionHash: definition.DefinitionHash, Kind: "draft", DeviceIDs: []string{attempt.DeviceID}, AttemptIDs: []string{attempt.AttemptID}, Lifecycle: "running"}
	ctx := context.Background()
	if err = o.Store.Put(ctx, "run", run.RunID, workspace.WorkspaceID, run); err != nil {
		t.Fatal(err)
	}
	if err = o.Store.Put(ctx, "attempt", attempt.AttemptID, workspace.WorkspaceID, attempt); err != nil {
		t.Fatal(err)
	}
	result, err := o.Workers.ExecuteAttempt(ctx, definition, attempt.TestID, attempt.AttemptID, attempt.DeviceID, "fixture", 10*time.Second)
	if err != nil || result["status"] != "completed" {
		t.Fatal("real failed assertion did not execute", result, err)
	}
	if _, err = o.Store.Get(ctx, "attempt", attempt.AttemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	if len(attempt.Checks) != 1 || attempt.Checks[0].Status != "fail" || attempt.Checks[0].Assertion == nil || len(attempt.EvidenceRefs) == 0 {
		t.Fatal("Worker did not record its actual executed oracle", attempt)
	}
	attempt.Lifecycle, attempt.SealedAt = "completed", store.Now()
	attempt.EvidenceComplete = evidenceComplete
	attempt.Verdict = Verdict(attempt)
	if attempt.Verdict.Headline != "fail" {
		t.Fatal(attempt)
	}
	run.Lifecycle, run.SealedAt, run.Verdict = "finished", store.Now(), attempt.Verdict
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{attempt.DeviceID: {Platform: "android", Kind: "physical"}})
	plan, err := makeRunPlan(run, definition)
	if err != nil {
		t.Fatal(err)
	}
	if err = o.Store.Batch(ctx, []store.Doc{{Kind: "attempt", ID: attempt.AttemptID, Workspace: workspace.WorkspaceID, Value: attempt}, {Kind: "run_plan", ID: run.RunID, Workspace: workspace.WorkspaceID, Value: plan}, {Kind: "run_native_scope", ID: run.RunID, Workspace: workspace.WorkspaceID, Value: emptyNativeScope(run)}}, "fixture.sealed_attempt", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	if err = o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	return o, workspace, run, attempt, source
}

func TestFailureTriageUsesFrozenAuthorSourceAndNeverChangesSealedHistory(t *testing.T) {
	o, workspace, run, attempt, source := failedAuthorTriageFixture(t, true)
	ctx := context.Background()
	before, err := o.Report(ctx, workspace.WorkspaceID, run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspace.Root, "App.swift"), []byte("DO_NOT_READ_TESTED_APP_SOURCE"), 0600); err != nil {
		t.Fatal(err)
	}
	var proposed any
	category, cited := "test_outdated", appendUnique([]string{}, attempt.EvidenceRefs...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		prompt := string(request.Messages[1].Content)
		if request.Model != "generate" || !strings.Contains(prompt, "FROZEN_AUTHOR_ORACLE") || strings.Contains(prompt, "DO_NOT_READ_TESTED_APP_SOURCE") {
			t.Error("triage used a wrong purpose or unfrozen source", request.Model, prompt)
		}
		value := map[string]any{"category": category, "summary": "The supplied target no longer identifies this authored value; human review is required.", "evidenceRefs": cited}
		if proposed != nil {
			value["suggestedPlan"] = proposed
		}
		if err := contracts.Validate("FailureTriageAssessment", value); err != nil {
			t.Error("fixture output violates formal contract", err)
		}
		raw, _ := json.Marshal(value)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(raw)}}}})
	}))
	defer server.Close()
	configureAgentModel(t, o, "generate", server.URL)
	var definition workersup.Definition
	if _, err = o.Store.GetInWorkspace(ctx, "definition", attempt.DefinitionHash, workspace.WorkspaceID, &definition); err != nil {
		t.Fatal(err)
	}
	snapshotBytes, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Manifest []struct {
			Options map[string]any `json:"options"`
		} `json:"manifest"`
	}
	if err = contracts.DecodeJSON(snapshotBytes, &document); err != nil {
		t.Fatal(err)
	}
	plan := func(expected string) map[string]any {
		options := map[string]any{}
		for name, value := range document.Manifest[0].Options {
			options[name] = value
		}
		return map[string]any{"options": options, "setup": []any{}, "cleanup": []any{}, "steps": []any{map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "shown", "selector": map[string]any{"id": "login"}, "matcher": "text", "expected": expected}}}}
	}
	proposed = plan("AUTHORED_ORACLE_9007199254740993🙂")
	result, err := o.TriageFailure(ctx, workspace.WorkspaceID, run.RunID, attempt.AttemptID)
	if err != nil || !result.ReviewRequired || result.SourceHash == "" || !strings.Contains(result.Patch, "FROZEN_AUTHOR_ORACLE") || !strings.Contains(result.ProposedSource, "AUTHORED_ORACLE_9007199254740993🙂") {
		t.Fatal(result, err)
	}
	if !strings.Contains(result.Patch, "-"+strings.Split(source, "\n")[0]) {
		t.Fatal("patch did not use original frozen bytes", result.Patch)
	}
	drafts, err := o.Store.List(ctx, "case_draft", workspace.WorkspaceID)
	if err != nil || len(drafts) != 0 {
		t.Fatal("triage saved or applied a draft", drafts, err)
	}
	after, err := o.Report(ctx, workspace.WorkspaceID, run.RunID)
	if err != nil || before["sealedPayloadBase64"] != after["sealedPayloadBase64"] || before["manifestHash"] != after["manifestHash"] {
		t.Fatal("triage rewrote the original sealed report", err)
	}
	changedScope := plan("AUTHORED_ORACLE_9007199254740993🙂")
	changedScope["options"].(map[string]any)["platforms"] = []string{"ios"}
	proposed = changedScope
	if _, err = o.TriageFailure(ctx, workspace.WorkspaceID, run.RunID, attempt.AttemptID); err == nil || err.Error() != "MODEL_TRIAGE_REQUIREMENTS_CHANGED" {
		t.Fatal("model silently removed the failing platform", err)
	}
	proposed = plan("observed value that would pass")
	if _, err = o.TriageFailure(ctx, workspace.WorkspaceID, run.RunID, attempt.AttemptID); err == nil || err.Error() != "MODEL_TRIAGE_ORACLE_CHANGED" {
		t.Fatal("model weakened an oracle", err)
	}
	proposed = nil
	cited = []string{"foreign-evidence"}
	if _, err = o.TriageFailure(ctx, workspace.WorkspaceID, run.RunID, attempt.AttemptID); err == nil || err.Error() != "MODEL_EVIDENCE_REF_OUT_OF_SCOPE" {
		t.Fatal("foreign evidence certified a cause", err)
	}
}

func TestFailureTriageIncompleteEvidenceCannotCertifyACauseOrOfferAPatch(t *testing.T) {
	o, workspace, run, attempt, _ := failedAuthorTriageFixture(t, false)
	category := "app_defect"
	refs := appendUnique([]string{}, attempt.EvidenceRefs...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(map[string]any{"category": category, "summary": "Evidence is incomplete.", "evidenceRefs": refs})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(raw)}}}})
	}))
	defer server.Close()
	configureAgentModel(t, o, "generate", server.URL)
	if _, err := o.TriageFailure(context.Background(), workspace.WorkspaceID, run.RunID, attempt.AttemptID); err == nil || err.Error() != "MODEL_TRIAGE_EVIDENCE_INCOMPLETE" {
		t.Fatal("missing evidence certified a cause", err)
	}
	category = "unverified"
	result, err := o.TriageFailure(context.Background(), workspace.WorkspaceID, run.RunID, attempt.AttemptID)
	if err != nil || result.Assessment.Category != "unverified" || result.ProposedSource != "" || result.Patch != "" {
		t.Fatal(result, err)
	}
}

func TestModelReviewConsumesActualNativeConditionEvidenceWithoutChangingVerdict(t *testing.T) {
	o, workspace, run, attempt, _ := failedAuthorTriageFixture(t, true)
	before, err := o.Report(context.Background(), workspace.WorkspaceID, run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	refs := appendUnique([]string{}, attempt.Checks[0].EvidenceRefs...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		body := string(request.Messages[1].Content)
		if !strings.Contains(body, "native-condition") || !strings.Contains(body, "AUTHORED_ORACLE_9007199254740993") {
			t.Error("review did not receive the executed oracle and its actual frame", body)
		}
		raw, _ := json.Marshal(map[string]any{"status": "fail", "publicExplanation": "The actual captured value differs from the authored expectation.", "evidenceRefs": refs})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(raw)}}}})
	}))
	defer server.Close()
	configureAgentModel(t, o, "generate", server.URL)
	review, err := o.ModelReview(context.Background(), workspace.WorkspaceID, attempt.AttemptID, "shown", o.Model)
	if err != nil {
		t.Fatal(review, err)
	}
	after, err := o.Report(context.Background(), workspace.WorkspaceID, run.RunID)
	if err != nil || before["sealedPayloadBase64"] != after["sealedPayloadBase64"] {
		t.Fatal("read-only review changed sealed history", err)
	}
}
