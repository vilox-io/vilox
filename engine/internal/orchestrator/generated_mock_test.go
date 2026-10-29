package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const generatedMockFlow = `case: Search empty result
requires:
  search-hit: network
  empty-state: ui
network: {scope: search-empty}
steps:
  - launch
  - tap: {id: search}
  - check: {id: search-hit, network: {rule: search-response, within: "10s"}}
  - check: {id: empty-state, ui: {id: empty, text: {equals: "No results"}}}
`
const generatedUIFlow = `case: Open screen
requires: {screen: ui}
steps:
  - launch
  - check: {id: screen, ui: {id: title, text: {equals: "Search"}}}
`

func proposedScopes() map[string]any {
	return map[string]any{"search-empty": []any{map[string]any{"id": "search-response", "action": "mock", "method": "GET", "host": "api.example.test", "path": "/search", "status": 200, "body": `{"items":[]}`}}}
}
func plannerOutput(source string, scopes map[string]any) map[string]any {
	result := map[string]any{"title": "Search empty result", "source": source, "publicExplanation": "Draft proposal from the supplied search interface; traffic and UI are not yet verified."}
	if scopes != nil {
		result["mockScopes"] = scopes
	}
	return result
}

// This is a local model-protocol fixture going through the production Gateway.
// It is neither real model quality acceptance nor a native-device test.
func localMockPlanner(t *testing.T, o *Orchestrator, output map[string]any) (*model.Gateway, func() string) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected model route %s %s", r.Method, r.URL.Path)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		requests = append(requests, string(raw))
		mu.Unlock()
		content, _ := json.Marshal(output)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	}))
	t.Cleanup(server.Close)
	gateway := model.New(o.Store, o.Evidence)
	_, err := configureModelConnection(context.Background(), gateway, "w", model.Config{ConnectionID: "generate", Protocol: "chat-completions", Provider: "local", Endpoint: server.URL + "/v1/chat/completions", Model: "protocol-fixture"}, "generate")
	if err != nil {
		t.Fatal(err)
	}
	return gateway, func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(requests, "\n") }
}
func assertSameJSON(t *testing.T, got, want any) {
	t.Helper()
	a, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(want)
	if e != nil {
		t.Fatal(e)
	}
	if string(a) != string(b) {
		t.Fatalf("JSON mismatch\ngot %s\nwant %s", a, b)
	}
}

func TestPlannerReceivesFlowSyntaxAcceptedByTheWorker(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	definition, err := o.Collect(ctx, "w", nil, nil, flowPlanningExample, map[string]string{"value": "sample", "expected": "Submitted: sample"})
	if err != nil || len(definition.Manifest) != 1 {
		t.Fatalf("planner syntax example did not compile: %v", err)
	}
	gateway, requestBody := localMockPlanner(t, o, plannerOutput(generatedUIFlow, nil))
	if _, err = o.PlanDraft(ctx, "w", "Verify the supplied input requirement", gateway); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err = json.Unmarshal([]byte(requestBody()), &request); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(requestBody(), "Authoritative output JSON Schema") ||
		!strings.Contains(requestBody(), "NetworkMockStateSpec") ||
		!strings.Contains(requestBody(), "exactly one rule is selected per request") ||
		!strings.Contains(requestBody(), "scrollIntoView") {
		t.Fatal("planner did not receive the canonical Mock schema and target-scroll syntax")
	}
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		var parts []struct {
			Text string `json:"text"`
		}
		if err = json.Unmarshal(message.Content, &parts); err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			var content []struct {
				Text string `json:"text"`
			}
			if json.Unmarshal([]byte(part.Text), &content) == nil {
				for _, item := range content {
					if strings.Contains(item.Text, flowPlanningExample) {
						return
					}
				}
			}
		}
	}
	t.Fatal("planner request omitted the executable Flow syntax reference")
}

func TestGeneratedMockFlowPersistsAndEntersTryAndFreezeSnapshot(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	workspace, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(workspace.Root, ".knowledge"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{"search.md": "GET https://api.example.test/search returns {items:[]}", ".knowledge/search.md": "No search results renders No results."} {
		if err = os.WriteFile(filepath.Join(workspace.Root, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gateway, requestBody := localMockPlanner(t, o, plannerOutput(generatedMockFlow, proposedScopes()))
	planned, err := o.PlanDraftWithContext(ctx, "w", "Verify search empty state", map[string]any{"empty": "No results"}, nil, "Open Search and submit", []string{"search.md"}, nil, gateway)
	if err != nil {
		t.Fatal(err)
	}
	draft := planned.(map[string]any)
	caseID := draft["caseId"].(string)
	assertSameJSON(t, draft["mockScopes"], proposedScopes())
	if draft["draft"] != true || draft["contextDigest"] == "" || draft["publicExplanation"] == nil {
		t.Fatal("missing reviewable proposal/context", draft)
	}
	for _, want := range []string{"search.md", "api.example.test/search", "Open Search and submit", "No results", "mockScopes", "不能捏造接口"} {
		if !strings.Contains(requestBody(), want) {
			t.Fatal("missing explicit context or proposal contract", want)
		}
	}
	var stored map[string]any
	if _, err = o.Store.Get(ctx, "case_draft", caseID, &stored); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, stored["mockScopes"], draft["mockScopes"])
	for _, kind := range []string{"run", "attempt", "input", "network_session"} {
		rows, e := o.Store.List(ctx, kind, "")
		if e != nil || len(rows) != 0 {
			t.Fatal("proposal performed execution", kind, e, len(rows))
		}
	}
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.TryDraft(ctx, "w", caseID, *draftRevision(t, o, "w", caseID), []string{"android"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	run = waitVerificationRun(t, o, run.RunID)
	if run.DefinitionHash != version.DefinitionHash || run.Verdict.Headline != "incomplete" {
		t.Fatal("fixture must preserve snapshot and stay all-skipped", run)
	}
	var definition workersup.Definition
	if _, err = o.Store.Get(ctx, "definition", version.DefinitionHash, &definition); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, definition.Config["mockScopes"], proposedScopes())
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, snapshot.Config["mockScopes"], proposedScopes())
	if snapshot.Config["planningContext"] == nil {
		t.Fatal("planning context lost")
	}
}
func TestPlannerMockReferenceAndRuleRejections(t *testing.T) {
	cases := []struct {
		name, source string
		scopes       map[string]any
		want         string
	}{
		{"missing-scope", generatedUIFlow, proposedScopes(), "CASE_PLAN_MISSING_NETWORK_SCOPE"},
		{"unknown-scope", strings.Replace(generatedMockFlow, "scope: search-empty", "scope: another", 1), proposedScopes(), "CASE_PLAN_NETWORK_SCOPE_MISSING"},
		{"missing-rule", strings.Replace(generatedMockFlow, "rule: search-response", "rule: absent", 1), proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"rule-only-in-other-scope", strings.Replace(generatedMockFlow, "rule: search-response", "rule: other-response", 1), map[string]any{"search-empty": proposedScopes()["search-empty"], "other-scope": []any{map[string]any{"id": "other-response", "action": "pass"}}}, "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"comment-only-rule", "case: Search\nrequires: {hit: network}\nnetwork: {scope: search-empty}\nsteps: [launch]\n# rule: search-response\n", proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"comment-only-scope", generatedUIFlow + "# network: {scope: search-empty, rule: search-response}\n", proposedScopes(), "CASE_PLAN_MISSING_NETWORK_SCOPE"},
		{"ui-obligation", strings.Replace(generatedMockFlow, "search-hit: network", "search-hit: ui", 1), proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"ui-takes-precedence", strings.Replace(generatedMockFlow, "network: {rule: search-response, within: \"10s\"}", "ui: {id: title}, network: {rule: search-response}", 1), proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"optional-only-check", strings.Replace(generatedMockFlow, "search-hit: network", "search-hit: {source: network, required: false}", 1), proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"no-mock-for-reference", generatedMockFlow, nil, "CASE_PLAN_NETWORK_SCOPE_MISSING"},
		{"empty-scope", generatedMockFlow, map[string]any{" ": []any{map[string]any{"id": "r", "action": "pass"}}}, "MODEL_OUTPUT_INVALID"},
		{"empty-rule-list", generatedMockFlow, map[string]any{"search-empty": []any{}}, "MODEL_OUTPUT_INVALID"},
		{"unknown-rule-field", generatedMockFlow, map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "pass", "unknown": true}}}, "MODEL_OUTPUT_INVALID"},
		{"duplicate-rule-id", generatedMockFlow, map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "pass"}, map[string]any{"id": "r", "action": "pass"}}}, "MOCK_SCOPE_INVALID"},
		{"unreachable-rule", generatedMockFlow, map[string]any{"search-empty": []any{map[string]any{"id": "search-response", "action": "mock", "method": "GET", "path": "/search", "status": 200, "body": "{}"}, map[string]any{"id": "never-selected", "action": "pass", "method": "GET", "path": "/search"}}}, "NETWORK_RULE_UNREACHABLE"},
		{"mock-without-status", generatedMockFlow, map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "mock"}}}, "MOCK_SCOPE_INVALID"},
		{"duplicate-yaml-key", generatedMockFlow + "network: {scope: search-empty}\n", proposedScopes(), "CASE_PLAN_FLOW_INVALID"},
		{"multiple-yaml-documents", generatedMockFlow + "---\ncase: second\n", proposedScopes(), "CASE_PLAN_FLOW_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := verificationFixture(t)
			gateway, _ := localMockPlanner(t, o, plannerOutput(tc.source, tc.scopes))
			_, err := o.PlanDraft(context.Background(), "w", "Search", gateway)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v want %s", err, tc.want)
			}
			rows, e := o.Store.List(context.Background(), "case_draft", "w")
			if e != nil || len(rows) != 1 {
				t.Fatal("rejected proposal persisted a draft", e, len(rows))
			}
		})
	}
}
func TestPlannerPreservesSuppliedMocksAndRejectsConflicts(t *testing.T) {
	for _, mode := range []string{"omitted", "identical", "changed", "removed"} {
		t.Run(mode, func(t *testing.T) {
			o, _ := verificationFixture(t)
			supplied := proposedScopes()
			var output map[string]any
			switch mode {
			case "omitted":
				output = plannerOutput(generatedMockFlow, nil)
			case "identical":
				output = plannerOutput(generatedMockFlow, proposedScopes())
			case "removed":
				output = plannerOutput(generatedMockFlow, map[string]any{})
			default:
				changed := proposedScopes()
				changed["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":["changed"]}`
				output = plannerOutput(generatedMockFlow, changed)
			}
			gateway, _ := localMockPlanner(t, o, output)
			result, err := o.PlanDraftWithContext(context.Background(), "w", "Search", nil, supplied, "", nil, nil, gateway)
			if mode == "changed" || mode == "removed" {
				if err == nil || err.Error() != "CASE_PLAN_MOCK_CONFLICT" {
					t.Fatal("supplied rules replaced", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, result.(map[string]any)["mockScopes"], supplied)
		})
	}
}
func TestPlannerAllowsUIOnlyAndDoesNotInventMissingModel(t *testing.T) {
	o, _ := verificationFixture(t)
	gateway, _ := localMockPlanner(t, o, plannerOutput(generatedUIFlow, nil))
	result, err := o.PlanDraft(context.Background(), "w", "Open screen", gateway)
	if err != nil {
		t.Fatal(err)
	}
	scopes, _ := result.(map[string]any)["mockScopes"].(map[string]any)
	if len(scopes) != 0 {
		t.Fatal("invented Mock")
	}
	// A separate unconfigured role cannot manufacture a deterministic draft.
	if _, err = o.PlanDraft(context.Background(), "w", "Open screen", nil); err == nil || err.Error() != "MODEL_GATEWAY_UNAVAILABLE" {
		t.Fatal(err)
	}
	unconfigured, _ := verificationFixture(t)
	if _, err = unconfigured.PlanDraft(context.Background(), "w", "Open screen", model.New(unconfigured.Store, unconfigured.Evidence)); err == nil || err.Error() != "MODEL_CAPABILITY_NOT_CONFIGURED" {
		t.Fatal(err)
	}
}
func TestMockScopeContractHasSameBoundsForPlanAndSave(t *testing.T) {
	invalid := []map[string]any{{" ": []any{map[string]any{"id": "r", "action": "pass"}}}, {"s": []any{}}}
	many := map[string]any{}
	for i := 0; i < 17; i++ {
		many[strings.Repeat("s", i+1)] = []any{map[string]any{"id": "r", "action": "pass"}}
	}
	invalid = append(invalid, many)
	rules := make([]any, 129)
	for i := range rules {
		rules[i] = map[string]any{"id": "r", "action": "pass"}
	}
	invalid = append(invalid, map[string]any{"s": rules})
	for _, scopes := range invalid {
		if contracts.Validate("PlannedCase", plannerOutput(generatedMockFlow, scopes)) == nil || validateMockScopes(context.Background(), scopes) == nil {
			t.Fatal("planner/save accepted unbounded or empty scopes", scopes)
		}
	}
}
