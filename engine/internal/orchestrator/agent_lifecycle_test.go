package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func liveAgentAttempt(t *testing.T) (*Orchestrator, contracts.Workspace, contracts.Attempt) {
	t.Helper()
	o, _, w := boundaryOrchestrator(t)
	w.Policy["modelEgress"] = "local-only"
	ctx := context.Background()
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	o.Authority = authority.New(o.Store, o.Evidence, o.Privacy, []providers.Provider{p})
	if _, err = o.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = o.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", DeviceID: hold.DeviceID, HoldID: hold.HoldID, DefinitionHash: "d", Lifecycle: "running", EvidenceComplete: true,
		Checks: []contracts.CheckResult{{ObligationID: "summary", Required: true, Source: "visual", SourceStrength: "model-review", Status: "not_run"}}}
	for _, doc := range []struct {
		kind, id string
		value    any
	}{
		{"run", "r", contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "d"}},
		{"exploration_definition", "d", ExplorationDefinition{Workspace: w}},
		{"attempt", "a", a},
	} {
		if err := o.Store.Put(ctx, doc.kind, doc.id, "w", doc.value); err != nil {
			t.Fatal(err)
		}
	}
	o.Model = model.New(o.Store, o.Privacy, o.Evidence)
	return o, w, a
}

func configureAgentModel(t *testing.T, o *Orchestrator, role, endpoint string) {
	t.Helper()
	config := model.Config{WorkspaceID: "w", Role: role, Provider: "local", Endpoint: endpoint, Model: role, Budget: model.Budget{MaxSteps: 4, MaxTokens: 100000, MaxWallMs: 10000, MaxOutputTokens: 100}}
	if err := o.Store.Put(context.Background(), "model_config", "w:"+role, "w", config); err != nil {
		t.Fatal(err)
	}
}

func TestAgentCheckUsesReviewerEvidenceAndCannotCertifyDeterministicSuccess(t *testing.T) {
	o, workspace, attempt := liveAgentAttempt(t)
	_ = o.Privacy.Keys.Set("secret/enum-password", []byte("pass"))
	workspace.Policy["secretRefs"] = []string{"keychain:vilox/enum-password"}
	if err := o.Store.Put(context.Background(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "reviewer" {
			t.Error("semantic check did not use independent reviewer", err)
		}
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(request.Messages[1].Content, &parts)
		var supplied []struct {
			Ref string `json:"evidenceRef"`
		}
		_ = json.Unmarshal([]byte(parts[0].Text), &supplied)
		refs := []string{}
		for _, item := range supplied {
			if item.Ref != "" {
				refs = append(refs, item.Ref)
			}
		}
		if len(refs) == 0 {
			t.Error("reviewer received no current evidence")
		}
		decision, _ := json.Marshal(map[string]any{"status": "pass", "publicExplanation": "observed fixture", "evidenceRefs": refs})
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, decision)
	}))
	defer server.Close()
	configureAgentModel(t, o, "reviewer", server.URL)
	check, err := o.agentCheck(context.Background(), "w", workspace, attempt, map[string]any{"obligationId": "summary", "expectation": "fixture summary is visible"})
	if err != nil || check.Status != "pass" || check.Method != "model_review" || len(check.EvidenceRefs) == 0 {
		t.Fatal(check, err)
	}
	if err := contracts.Validate("CheckResult", check); err != nil {
		t.Fatal("model control enum changed under business-data redaction", err)
	}
	if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	attempt.Lifecycle = "completed"
	if verdict := Verdict(attempt); verdict.Headline == "pass" {
		t.Fatal("model check became deterministic success", verdict)
	}
}

func TestWatchWithholdsEarlierFramesWhenSensitivePolicyChangesWhileWaiting(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	responseSent := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"value\":\"later-secret-991\",\"publicExplanation\":\"fixture\",\"evidenceRefs\":[]}"}}]}`)
		responseSent <- struct{}{}
	}))
	defer server.Close()
	configureAgentModel(t, o, "planner", server.URL)
	type outcome struct {
		value any
		err   error
	}
	done := make(chan outcome, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		value, err := o.agentWatch(ctx, "w", attempt, map[string]any{"instruction": "read fixture", "schema": map[string]any{"type": "string"}, "durationMs": 2000, "intervalMs": 10000})
		done <- outcome{value, err}
	}()
	select {
	case <-responseSent:
	case <-ctx.Done():
		t.Fatal("watch did not reach its model request")
	}
	// The first result has returned from inference; the long sampling interval
	// leaves an explicit window for a policy update before watch returns.
	time.Sleep(80 * time.Millisecond)
	_ = o.Privacy.Keys.Set("secret/new-field", []byte("later-secret-991"))
	w, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	w.Policy["secretRefs"] = []string{"keychain:vilox/new-field"}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.err == nil || result.value != nil {
			t.Fatal("old captured content escaped a changed privacy boundary", result)
		}
	case <-ctx.Done():
		t.Fatal("watch did not finish within its own budget")
	}
}

func TestWatchDeadlineCancelsInferenceAndRetainsExplicitIncompleteResult(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	configureAgentModel(t, o, "planner", server.URL)
	start := time.Now()
	result, err := o.agentWatch(context.Background(), "w", attempt, map[string]any{"instruction": "watch fixture", "schema": map[string]any{"type": "boolean"}, "durationMs": 2000, "intervalMs": 10000})
	if err != nil || time.Since(start) > 4*time.Second {
		t.Fatal("watch exceeded its deadline", result, err)
	}
	if result.(map[string]any)["status"] != "incomplete" {
		t.Fatal(result)
	}
	select {
	case <-entered:
	default:
		t.Fatal("test did not reach inference")
	}
}

func TestAttachmentsSurviveSealingWithOriginalScreenshotRegionAndName(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	ctx := context.Background()
	shot, err := o.artifactScreenshot(ctx, "w", attempt, map[string]any{"selector": map[string]any{"id": "username"}})
	if err != nil {
		t.Fatal(err)
	}
	image := shot.(map[string]any)
	if _, err := o.artifactAttach(ctx, "w", attempt, map[string]any{"name": "field screenshot", "contentType": "image/png", "evidenceId": image["evidenceId"], "bounds": image["bounds"]}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.Get(ctx, "attempt", attempt.AttemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	if len(attempt.Attachments) != 1 || len(attempt.Attachments[0].Bounds) != 4 {
		t.Fatal("attachment region lost before sealing", attempt.Attachments)
	}
	attempt.Lifecycle = "completed"
	attempt.SealedAt = store.Now()
	attempt.Verdict = Verdict(attempt)
	run := contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "d", DeviceIDs: []string{attempt.DeviceID}, AttemptIDs: []string{attempt.AttemptID}, Lifecycle: "finished", SealedAt: store.Now(), Verdict: attempt.Verdict}
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "attempt", ID: attempt.AttemptID, Workspace: "w", Value: attempt}, {Kind: "run_native_scope", ID: "r", Workspace: "w", Value: emptyNativeScope(run)}}, "fixture.sealed", "r", nil); err != nil {
		t.Fatal(err)
	}
	if err := o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	report, err := o.Report(ctx, "w", "r")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(report["attempts"])
	var sealed []contracts.Attempt
	if err := contracts.DecodeJSON(raw, &sealed); err != nil || len(sealed) != 1 || len(sealed[0].Attachments) != 1 {
		t.Fatal("sealed report omitted author attachment", string(raw), err)
	}
	attachment := sealed[0].Attachments[0]
	if attachment.Name != "field screenshot" || attachment.ContentType != "image/png" || attachment.EvidenceID != image["evidenceId"] || len(attachment.Bounds) != 4 {
		t.Fatal("sealed report changed attachment provenance", attachment)
	}
}
