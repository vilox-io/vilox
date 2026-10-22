package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func reviewOracle(t *testing.T, o *Orchestrator, source, strength, operation string, params map[string]any) *contracts.ExecutedCheckAssertion {
	t.Helper()
	pc, _, err := o.privacyBoundary(context.Background(), "w")
	if err != nil {
		t.Fatal(err)
	}
	result := captureExecutedAssertion(pc, contracts.CheckResult{ObligationID: "same", Source: source, SourceStrength: strength}, executedCheckRequest{operation, params})
	if err := contracts.Validate("ExecutedCheckAssertion", result); err != nil {
		t.Fatal(result, err)
	}
	return result
}
func reviewAttempt(t *testing.T, o *Orchestrator, id, source, strength string, assertion *contracts.ExecutedCheckAssertion, refs []string) contracts.Attempt {
	t.Helper()
	a := contracts.Attempt{AttemptID: id, RunID: "r", DeviceID: "device", BindingID: "binding", Lifecycle: "completed", SealedAt: "sealed", EvidenceComplete: true,
		Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0}, Checks: []contracts.CheckResult{{ObligationID: "same", Required: true, Source: source, SourceStrength: strength, Method: "deterministic", Status: "pass", Assertion: assertion, EvidenceRefs: refs}}}
	for _, doc := range []struct {
		kind, id string
		value    any
	}{{"run", "r", contracts.Run{RunID: "r", WorkspaceID: "w", Lifecycle: "completed", SealedAt: "sealed", Verdict: a.Verdict}}, {"attempt", id, a}} {
		if err := o.Store.Put(context.Background(), doc.kind, doc.id, "w", doc.value); err != nil {
			t.Fatal(err)
		}
	}
	return a
}
func reviewProvider(t *testing.T, o *Orchestrator, inspect func([]map[string]any), statuses ...string) *atomic.Int32 {
	t.Helper()
	o.Model = model.New(o.Store, o.Privacy, o.Evidence)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(request.Messages[1].Content, &parts)
		var supplied []map[string]any
		if len(parts) == 0 || json.Unmarshal([]byte(parts[0].Text), &supplied) != nil {
			t.Error("missing model prompt")
			return
		}
		if inspect != nil {
			inspect(supplied)
		}
		refs := []string{}
		for _, item := range supplied {
			if ref, ok := item["evidenceRef"].(string); ok {
				refs = append(refs, ref)
			}
		}
		status := "unverified"
		if len(statuses) > 0 {
			status = statuses[0]
		}
		output, _ := json.Marshal(map[string]any{"status": status, "publicExplanation": "isolated provider fixture", "evidenceRefs": refs})
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, output)
	}))
	t.Cleanup(server.Close)
	configureAgentModel(t, o, "reviewer", server.URL)
	return &calls
}
func reviewEvidence(t *testing.T, o *Orchestrator, kind string, body any, sensitive bool) string {
	t.Helper()
	data, _ := json.Marshal(body)
	item, err := o.Evidence.Put(context.Background(), "w", kind, data, sensitive, map[bool]string{false: "masked", true: "unmasked"}[sensitive])
	if err != nil {
		t.Fatal(err)
	}
	return item.EvidenceID
}

func TestExecutedAssertionCapturesAllTypedOraclesAndNullPresence(t *testing.T) {
	o, _, _ := boundaryOrchestrator(t)
	webSelector := map[string]any{"steps": []any{map[string]any{"kind": "css", "value": "#target"}}}
	rows := []struct {
		source, strength, op, branch string
		params                       map[string]any
	}{
		{"ui", "platform-tree", "check.ui", "ui", map[string]any{"selector": map[string]any{"id": "title"}, "matcher": "text", "expected": "declared title"}},
		{"ui", "platform-tree", "check.ui", "ui", map[string]any{"selector": map[string]any{"id": "check"}, "matcher": "checked", "expected": false}},
		{"network", "target-app", "check.network", "network", map[string]any{"rule": "authored-rule", "sourceStrength": "route-only", "timeoutMs": 4321}},
		{"backend", "http-response", "check.backend", "backend", map[string]any{"path": "/account", "expected": nil}},
		{"value", "author-value", "check.value", "value", map[string]any{"actual": "do not store actual", "expected": nil}},
		{"visual", "odiff", "check.visual", "visual", map[string]any{"baseline": "approved", "evidenceId": "expected-frame", "hash": strings.Repeat("a", 64)}},
		{"ui", "dom-tree", "check.web", "web", map[string]any{"contextId": "page", "selector": webSelector, "matcher": "value", "expected": nil, "negated": true, "timeoutMs": 8765}},
		{"visual", "model-review", "agent.check", "agent", map[string]any{"expectation": "declared semantic expectation"}},
	}
	for _, row := range rows {
		t.Run(row.op+row.branch+fmt.Sprint(row.params["matcher"]), func(t *testing.T) {
			row.params["obligationId"] = "same"
			got := reviewOracle(t, o, row.source, row.strength, row.op, row.params)
			if got.State != "available" {
				t.Fatal(got)
			}
			raw, _ := json.Marshal(got)
			if bytes.Contains(raw, []byte("do not store actual")) {
				t.Fatal("observed actual became an oracle")
			}
			if row.branch == "backend" || row.branch == "value" || row.branch == "web" {
				if !bytes.Contains(raw, []byte(`"expected":null`)) {
					t.Fatal("explicit null lost", string(raw))
				}
			}
			if got.Network != nil && got.Network.SourceStrength != "target-app" {
				t.Fatal("caller downgraded the frozen obligation", got)
			}
			if got.Web != nil && (!got.Web.Negated || got.Web.TimeoutMs != 8765) {
				t.Fatal("web assertion semantics lost", got)
			}
			c := contracts.CheckResult{ObligationID: "same", Source: row.source, Method: "deterministic", Status: "not_run", Assertion: got}
			if contracts.Validate("CheckResult", c) == nil {
				t.Fatal("not_run check accepted an oracle")
			}
			if contracts.Validate("method:model.review", map[string]any{"attemptId": "a", "obligationId": "same", "evidenceRefs": []string{"raw"}}) == nil {
				t.Fatal("legacy caller roots accepted")
			}
		})
	}
	missing := reviewOracle(t, o, "backend", "http-response", "check.backend", map[string]any{"obligationId": "same", "path": "/account"})
	if missing.State != "unavailable" || missing.Reason != "expectation_missing" {
		t.Fatal("missing and explicit null conflated", missing)
	}
}

func TestExecutedAssertionIsWrittenInTheCheckCASAndPreservesDifferentExpectedValues(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	ctx := context.Background()
	for i, expected := range []string{"first expected", "second expected"} {
		id := fmt.Sprint("attempt-", i)
		a := contracts.Attempt{AttemptID: id, RunID: "r", Checks: []contracts.CheckResult{{ObligationID: "same", Source: "backend", SourceStrength: "http-response", Status: "not_run"}}}
		if err := o.Store.Put(ctx, "attempt", id, "w", a); err != nil {
			t.Fatal(err)
		}
		c, err := o.recordCheck(ctx, w, a, "same", "backend", "http-response", "unverified", nil, "unavailable observation", executedCheckRequest{"check.backend", map[string]any{"obligationId": "same", "path": "/account", "expected": expected}})
		if err != nil || c.Assertion == nil || c.Assertion.Backend == nil || c.Assertion.Backend.Expected != expected {
			t.Fatal(c, err)
		}
		var saved contracts.Attempt
		if _, err = o.Store.Get(ctx, "attempt", id, &saved); err != nil || !equalAssertionJSON(c.Assertion, saved.Checks[0].Assertion) {
			t.Fatal(saved, err)
		}
	}
	a := contracts.Attempt{AttemptID: "private", RunID: "r", Checks: []contracts.CheckResult{{ObligationID: "same", Source: "backend", Status: "not_run"}}}
	_ = o.Store.Put(ctx, "attempt", a.AttemptID, "w", a)
	c, err := o.recordCheck(ctx, w, a, "same", "backend", "http-response", "pass", nil, "", executedCheckRequest{"check.backend", map[string]any{"obligationId": "same", "path": "/account", "expected": boundarySecret}})
	if err != nil || c.Assertion == nil || c.Assertion.State != "unavailable" || c.Assertion.Reason != "privacy_redacted" {
		t.Fatal(c, err)
	}
	var saved contracts.Attempt
	_, _ = o.Store.Get(ctx, "attempt", a.AttemptID, &saved)
	raw, _ := json.Marshal(saved)
	if bytes.Contains(raw, []byte(boundarySecret)) || bytes.Contains(raw, []byte(`"expected"`)) {
		t.Fatal("private oracle retained", string(raw))
	}
}

func TestModelReviewUsesExactAssertionAndSafeBackendRootsWithoutChangingSealedAttempt(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	w.Policy["modelEgress"] = "local-only"
	_ = o.Store.Put(context.Background(), "workspace", "w", "w", w)
	public := reviewEvidence(t, o, "backend_response", map[string]any{"method": "GET", "path": "/account", "response": map[string]any{"tier": "actual"}}, false)
	raw := reviewEvidence(t, o, "response_body", map[string]any{"credential": "private-body-marker"}, true)
	exchange := reviewEvidence(t, o, "network_exchange", map[string]any{"credential": "private-exchange-marker"}, true)
	for i, expected := range []string{"declared-A", "declared-B"} {
		assertion := reviewOracle(t, o, "backend", "http-response", "check.backend", map[string]any{"obligationId": "same", "path": "/account", "expected": expected})
		a := reviewAttempt(t, o, fmt.Sprint("a", i), "backend", "http-response", assertion, []string{public, raw, exchange})
		want, _ := json.Marshal(a)
		calls := reviewProvider(t, o, func(prompt []map[string]any) {
			body, _ := json.Marshal(prompt)
			if !bytes.Contains(body, []byte(expected)) || bytes.Contains(body, []byte("private-body-marker")) || bytes.Contains(body, []byte(raw)) || bytes.Contains(body, []byte(exchange)) {
				t.Error("wrong assertion or raw roots reached model", string(body))
			}
			refs := []string{}
			for _, p := range prompt {
				if x, ok := p["evidenceRef"].(string); ok {
					refs = append(refs, x)
				}
			}
			if len(refs) != 1 || refs[0] != public {
				t.Error("model received wrong roots", refs)
			}
		})
		result, err := o.ModelReview(context.Background(), "w", a.AttemptID, "same", o.Model)
		if err != nil || calls.Load() != 1 {
			t.Fatal(result, err, calls.Load())
		}
		var saved contracts.Attempt
		_, _ = o.Store.Get(context.Background(), "attempt", a.AttemptID, &saved)
		got, _ := json.Marshal(saved)
		if !bytes.Equal(want, got) || len(saved.Checks[0].EvidenceRefs) != 3 {
			t.Fatal("readonly review changed sealed facts or dropped raw report roots")
		}
	}
}

func TestModelReviewRejectsUnavailableUnsupportedAndCrossScopeBeforeProvider(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	w.Policy["modelEgress"] = "local-only"
	_ = o.Store.Put(context.Background(), "workspace", "w", "w", w)
	good := reviewOracle(t, o, "backend", "http-response", "check.backend", map[string]any{"obligationId": "same", "path": "/account", "expected": nil})
	ref := reviewEvidence(t, o, "backend_response", map[string]any{"response": nil}, false)
	calls := reviewProvider(t, o, nil)
	for _, row := range []struct {
		name, source, code string
		oracle             *contracts.ExecutedCheckAssertion
		refs               []string
	}{
		{"legacy", "backend", "REVIEW_ASSERTION_UNAVAILABLE", nil, []string{ref}},
		{"redacted", "backend", "REVIEW_ASSERTION_UNAVAILABLE", &contracts.ExecutedCheckAssertion{State: "unavailable", Reason: "privacy_redacted"}, []string{ref}},
		{"no-context", "backend", "REVIEW_CONTEXT_UNAVAILABLE", good, nil},
		{"value", "value", "REVIEW_SOURCE_UNSUPPORTED", reviewOracle(t, o, "value", "author-value", "check.value", map[string]any{"obligationId": "same", "actual": 1, "expected": 1}), []string{ref}},
		{"web", "ui", "REVIEW_SOURCE_UNSUPPORTED", reviewOracle(t, o, "ui", "dom-tree", "check.web", map[string]any{"obligationId": "same", "contextId": "page", "selector": map[string]any{"steps": []any{map[string]any{"kind": "css", "value": "#x"}}}, "matcher": "count", "expected": nil, "negated": true}), []string{ref}},
	} {
		t.Run(row.name, func(t *testing.T) {
			a := reviewAttempt(t, o, row.name, row.source, "", row.oracle, row.refs)
			if _, err := o.ModelReview(context.Background(), "w", a.AttemptID, "same", o.Model); err == nil || err.Error() != row.code {
				t.Fatal(err, row.code)
			}
		})
	}
	a := reviewAttempt(t, o, "foreign", "backend", "http-response", good, []string{ref})
	if _, err := o.ModelReview(context.Background(), "other", a.AttemptID, "same", o.Model); err == nil {
		t.Fatal("foreign attempt accepted")
	}
	if _, err := o.ModelReview(context.Background(), "w", a.AttemptID, "different-check", o.Model); err == nil || err.Error() != "CHECK_NOT_FROZEN" {
		t.Fatal(err)
	}
	w.Privacy["sensitiveHeaders"] = []string{"X-New-Private"}
	_ = o.Store.Put(context.Background(), "workspace", "w", "w", w)
	if _, err := o.ModelReview(context.Background(), "w", a.AttemptID, "same", o.Model); err == nil || err.Error() != "REVIEW_ASSERTION_PRIVACY_CHANGED" {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("unreviewable check reached provider", calls.Load())
	}
}

func TestModelReviewNetworkSelectsBoundFlowAndRetainsRawRoots(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	w.Policy["modelEgress"] = "local-only"
	_ = o.Store.Put(context.Background(), "workspace", "w", "w", w)
	assertion := reviewOracle(t, o, "network", "target-app", "check.network", map[string]any{"obligationId": "same", "rule": "authored-rule"})
	flow := contracts.Flow{FlowID: "flow", BindingID: "binding", DeviceID: "device", RuleID: "authored-rule", Lifecycle: "closed", AppIdentity: "verified"}
	safe := reviewEvidence(t, o, "network_flow", flow, false)
	raw := reviewEvidence(t, o, "response_body", "private-network-body", true)
	a := reviewAttempt(t, o, "network", "network", "target-app", assertion, []string{safe, raw})
	calls := reviewProvider(t, o, func(parts []map[string]any) {
		body, _ := json.Marshal(parts)
		if bytes.Contains(body, []byte(raw)) || bytes.Contains(body, []byte("private-network-body")) {
			t.Error("raw body egress")
		}
	})
	if _, err := o.ModelReview(context.Background(), "w", a.AttemptID, "same", o.Model); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	a.BindingID = "another-attempt-binding"
	_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
	if _, err := o.ModelReview(context.Background(), "w", a.AttemptID, "same", o.Model); err == nil || err.Error() != "REVIEW_CONTEXT_UNAVAILABLE" || calls.Load() != 1 {
		t.Fatal("another binding's flow reused", err, calls.Load())
	}
}

func TestCheckProducersCaptureAssertionsOnActualAndEarlyUnverifiedPaths(t *testing.T) {
	t.Run("backend-null", func(t *testing.T) {
		o, _, w := boundaryOrchestrator(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "null") }))
		defer server.Close()
		w.BackendOrigins = []string{server.URL}
		_ = o.Store.Put(context.Background(), "workspace", "w", "w", w)
		a := reviewAttempt(t, o, "backend-null", "backend", "http-response", nil, nil)
		a.SealedAt = ""
		a.Checks[0].Status = "not_run"
		_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
		got, err := o.checkBackend(context.Background(), w, a, map[string]any{"obligationId": "same", "path": "/account", "expected": nil})
		if err != nil || got.Status != "pass" || got.Assertion == nil || got.Assertion.Backend == nil || got.Assertion.Backend.Expected != nil {
			t.Fatal(got, err)
		}
	})
	t.Run("network-unbound", func(t *testing.T) {
		o, _, w := boundaryOrchestrator(t)
		a := reviewAttempt(t, o, "no-binding", "network", "target-app", nil, nil)
		a.SealedAt = ""
		a.BindingID = ""
		a.Checks[0].Status = "not_run"
		_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
		got, err := o.checkNetwork(context.Background(), w, a, map[string]any{"obligationId": "same", "rule": "authored-rule"})
		if err != nil || got.Status != "unverified" || got.Assertion == nil || got.Assertion.Network == nil || got.Assertion.Network.SourceStrength != "target-app" {
			t.Fatal(got, err)
		}
	})
	t.Run("ui-actual", func(t *testing.T) {
		o, w, a := liveAgentAttempt(t)
		a.Checks = []contracts.CheckResult{{ObligationID: "same", Source: "ui", SourceStrength: "platform-tree", Status: "not_run"}}
		_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
		got, err := o.checkUI(context.Background(), w, a, map[string]any{"obligationId": "same", "selector": map[string]any{"id": "login"}, "matcher": "text", "expected": "authored missing title"})
		if err != nil || got.Assertion == nil || got.Assertion.UI == nil || got.Assertion.UI.Expected != "authored missing title" {
			t.Fatal(got, err)
		}
	})
	t.Run("visual-observation-unavailable", func(t *testing.T) {
		o, _, w := boundaryOrchestrator(t)
		a := reviewAttempt(t, o, "visual-early", "visual", "odiff", nil, nil)
		a.SealedAt = ""
		a.DefinitionHash = "frozen-visual"
		a.Checks[0].Status = "not_run"
		_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
		def := workersup.Definition{Config: map[string]any{"frozenBaselines": map[string]any{"approved": map[string]any{"workspaceId": "w", "evidenceId": "expected-frame", "hash": strings.Repeat("a", 64)}}}}
		_ = o.Store.Put(context.Background(), "definition", a.DefinitionHash, "w", def)
		got, err := o.checkVisual(context.Background(), w, a, map[string]any{"obligationId": "same", "baseline": "approved"})
		if err != nil || got.Status != "unverified" || got.Assertion == nil || got.Assertion.Visual == nil || got.Assertion.Visual.EvidenceID != "expected-frame" || got.Assertion.Visual.Hash != strings.Repeat("a", 64) {
			t.Fatal(got, err)
		}
	})

	t.Run("web-unavailable", func(t *testing.T) {
		o, _, w := boundaryOrchestrator(t)
		a := reviewAttempt(t, o, "web-early", "ui", "dom-tree", nil, nil)
		a.SealedAt = ""
		a.Checks[0].Status = "not_run"
		_ = o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a)
		got, err := o.checkWeb(context.Background(), w, a, map[string]any{"obligationId": "same", "contextId": "missing-page", "selector": map[string]any{"steps": []any{map[string]any{"kind": "css", "value": "#x"}}}, "matcher": "text", "expected": "expected title", "negated": true})
		if err != nil || got.Status != "unverified" || got.Assertion == nil || got.Assertion.Web == nil || !got.Assertion.Web.Negated {
			t.Fatal(got, err)
		}
	})
	t.Run("agent-unconfigured", func(t *testing.T) {
		o, w, a := liveAgentAttempt(t)
		got, err := o.agentCheck(context.Background(), "w", w, a, map[string]any{"obligationId": "summary", "expectation": "author expectation"})
		if err != nil || got.Status != "unverified" || got.Assertion == nil || got.Assertion.Agent == nil || got.Assertion.Agent.Expectation != "author expectation" {
			t.Fatal(got, err)
		}
	})
}

func TestAgentCheckNeverSendsAlteredExpectationOnPromptPrivacyConflict(t *testing.T) {
	o, w, a := liveAgentAttempt(t)
	_ = o.Privacy.Keys.Set("secret/collision", []byte("Evaluate"))
	w.Policy["secretRefs"] = []string{"keychain:vilox/collision"}
	if err := o.Store.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	calls := reviewProvider(t, o, nil)
	got, err := o.agentCheck(context.Background(), "w", w, a, map[string]any{"obligationId": "summary", "expectation": "author expectation"})
	if err != nil || got.Status != "unverified" || got.Assertion == nil || got.Assertion.Agent == nil || got.Assertion.Agent.Expectation != "author expectation" || calls.Load() != 0 {
		t.Fatal("modified expectation reached provider", got, err, calls.Load())
	}
}

func TestValueProducerRecordsOnlyExecutedExpectedValue(t *testing.T) {
	o, _, a := liveAgentAttempt(t)
	a.Checks = []contracts.CheckResult{{ObligationID: "same", Source: "value", SourceStrength: "author-value", Status: "not_run"}}
	if err := o.Store.Put(context.Background(), "attempt", a.AttemptID, "w", a); err != nil {
		t.Fatal(err)
	}
	got, err := waitingOp(context.Background(), o, a, "check.value", map[string]any{"obligationId": "same", "actual": map[string]any{"observed": "actual-only-marker"}, "expected": nil})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(got)
	var result contracts.CheckResult
	if json.Unmarshal(data, &result) != nil || result.Assertion == nil || result.Assertion.Value == nil || result.Assertion.Value.Expected != nil {
		t.Fatal(string(data))
	}
	oracle, _ := json.Marshal(result.Assertion)
	if strings.Contains(string(oracle), "actual-only-marker") || !strings.Contains(string(oracle), `"expected":null`) {
		t.Fatal(string(oracle))
	}
}

func TestModelReviewUIUsesExecutedExpectedAndVisualRequiresBothFrames(t *testing.T) {
	o, _, a := liveAgentAttempt(t)
	observation, err := o.agentObservation(context.Background(), "w", a)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := o.agentObservation(context.Background(), "w", a)
	if err != nil {
		t.Fatal(err)
	}
	goals := []string{}
	calls := reviewProvider(t, o, func(items []map[string]any) { goals = append(goals, items[0]["text"].(string)) })
	for index, expected := range []string{"authored title A", "authored title B"} {
		assertion := reviewOracle(t, o, "ui", "platform-tree", "check.ui", map[string]any{"obligationId": "same", "selector": map[string]any{"id": "login"}, "matcher": "text", "expected": expected})
		attempt := reviewAttempt(t, o, fmt.Sprintf("ui-review-%d", index), "ui", "platform-tree", assertion, []string{observation.TreeRef, observation.ScreenshotRef})
		if _, err = o.ModelReview(context.Background(), "w", attempt.AttemptID, "same", o.Model); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(goals[index], expected) {
			t.Fatal("expected oracle missing", goals[index])
		}
	}
	_, item, release, err := o.Evidence.ReadModelOwned(context.Background(), observation.ScreenshotRef, "w", mustReviewPrivacy(t, o))
	if err != nil {
		t.Fatal(err)
	}
	release()
	assertion := reviewOracle(t, o, "visual", "odiff", "check.visual", map[string]any{"obligationId": "same", "baseline": "approved", "evidenceId": item.EvidenceID, "hash": item.Hash})
	visual := reviewAttempt(t, o, "visual-review", "visual", "odiff", assertion, []string{item.EvidenceID})
	if _, err = o.ModelReview(context.Background(), "w", visual.AttemptID, "same", o.Model); err == nil || err.Error() != "REVIEW_CONTEXT_UNAVAILABLE" || calls.Load() != 2 {
		t.Fatal("missing actual frame inferred", err, calls.Load())
	}
	visual.Checks[0].EvidenceRefs = append(visual.Checks[0].EvidenceRefs, actual.ScreenshotRef)
	if err = o.Store.Put(context.Background(), "attempt", visual.AttemptID, "w", visual); err != nil {
		t.Fatal(err)
	}
	if _, err = o.ModelReview(context.Background(), "w", visual.AttemptID, "same", o.Model); err != nil || calls.Load() != 3 {
		t.Fatal("expected and actual frames not accepted", err, calls.Load())
	}
	visual.Checks[0].Assertion.Visual.Hash = strings.Repeat("b", 64)
	if err = o.Store.Put(context.Background(), "attempt", visual.AttemptID, "w", visual); err != nil {
		t.Fatal(err)
	}
	if _, err = o.ModelReview(context.Background(), "w", visual.AttemptID, "same", o.Model); err == nil || err.Error() != "REVIEW_BASELINE_HASH_MISMATCH" || calls.Load() != 3 {
		t.Fatal("baseline hash mismatch reached provider", err, calls.Load())
	}
}
func mustReviewPrivacy(t *testing.T, o *Orchestrator) *privacy.Context {
	t.Helper()
	pc, _, err := o.privacyBoundary(context.Background(), "w")
	if err != nil {
		t.Fatal(err)
	}
	return pc
}

func TestModelReviewPreservesTypedResultStatusUnderBusinessSecretCollision(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	_ = o.Privacy.Keys.Set("secret/status", []byte("pass"))
	w.Policy["secretRefs"] = []string{"keychain:vilox/status"}
	if err := o.Store.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	ref := reviewEvidence(t, o, "backend_response", map[string]any{"tier": "basic"}, false)
	oracle := reviewOracle(t, o, "backend", "http-response", "check.backend", map[string]any{"obligationId": "same", "path": "/account", "expected": map[string]any{"tier": "basic"}})
	attempt := reviewAttempt(t, o, "typed-output", "backend", "http-response", oracle, []string{ref})
	calls := reviewProvider(t, o, nil, "pass")
	result, err := o.ModelReview(context.Background(), "w", attempt.AttemptID, "same", o.Model)
	if err != nil || contracts.Validate("ModelReview", result) != nil || result.(map[string]any)["status"] != "pass" || calls.Load() != 1 {
		t.Fatal("typed protocol status was redacted as business data", result, err, calls.Load())
	}
}
