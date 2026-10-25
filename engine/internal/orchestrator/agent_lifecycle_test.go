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
	o, w, a, _ := liveAgentFixture(t)
	return o, w, a
}
func liveAgentFixture(t *testing.T) (*Orchestrator, contracts.Workspace, contracts.Attempt, *testdevice.Provider) {
	t.Helper()
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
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
	o.Model = model.New(o.Store, o.Evidence)
	return o, w, a, p
}

func configureAgentModel(t *testing.T, o *Orchestrator, role, endpoint string) {
	t.Helper()
	protocol := "chat-completions"
	if role == "decide" {
		protocol = "openai-decisions"
	}
	config := model.Config{WorkspaceID: "w", ConnectionID: role, Protocol: protocol, Provider: "local", Endpoint: endpoint, Model: role}
	if _, err := configureModelConnection(context.Background(), o.Model, "w", config, role); err != nil {
		t.Fatal(err)
	}
}

func TestAgentCheckUsesReviewerEvidenceAndCannotCertifyDeterministicSuccess(t *testing.T) {
	o, workspace, attempt := liveAgentAttempt(t)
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
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "vision" {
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
	configureAgentModel(t, o, "vision", server.URL)
	check, err := o.agentCheck(context.Background(), "w", workspace, attempt, map[string]any{"obligationId": "summary", "expectation": "fixture summary is visible"})
	if err != nil || check.Status != "pass" || check.Method != "model_review" || len(check.EvidenceRefs) == 0 {
		t.Fatal(check, err)
	}
	if err := contracts.Validate("CheckResult", check); err != nil {
		t.Fatal("model result violated the typed check contract", err)
	}
	if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
		t.Fatal(err)
	}
	attempt.Lifecycle = "completed"
	if verdict := Verdict(attempt); verdict.Headline == "pass" {
		t.Fatal("model check became deterministic success", verdict)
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
	configureAgentModel(t, o, "generate", server.URL)
	start := time.Now()
	result, err := o.agentWatch(context.Background(), "w", attempt, map[string]any{"projection": "tree", "instruction": "watch fixture", "schema": map[string]any{"type": "boolean"}, "durationMs": 2000, "intervalMs": 10000})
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
