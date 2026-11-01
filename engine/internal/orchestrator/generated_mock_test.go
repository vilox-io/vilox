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

var generatedMockFlow = generatedPlanSource("Search empty result", generatedMockPlan())
var generatedUIFlow = generatedPlanSource("Open screen", generatedUIPlan())

func generatedPlanSource(title string, plan any) string {
	source, err := compileAuthorPlan(title, plan)
	if err != nil {
		panic(err)
	}
	return source
}

func generatedMockPlan() map[string]any {
	return map[string]any{"options": map[string]any{"requires": map[string]any{"search-hit": "network", "empty-state": "ui"}, "network": map[string]any{"scope": "search-empty"}}, "setup": []any{}, "cleanup": []any{}, "steps": []any{
		map[string]any{"operation": "launch", "params": map[string]any{}},
		map[string]any{"operation": "native.action", "params": map[string]any{"action": "tap", "selector": map[string]any{"id": "search"}}},
		map[string]any{"operation": "check.network", "params": map[string]any{"obligationId": "search-hit", "rule": "search-response", "timeoutMs": 10000}},
		map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "empty-state", "selector": map[string]any{"id": "empty"}, "matcher": "text", "expected": "No results"}},
	}}
}
func generatedUIPlan() map[string]any {
	return map[string]any{"options": map[string]any{"requires": map[string]any{"screen": "ui"}}, "setup": []any{}, "cleanup": []any{}, "steps": []any{
		map[string]any{"operation": "launch", "params": map[string]any{}},
		map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "screen", "selector": map[string]any{"id": "title"}, "matcher": "text", "expected": "Search"}},
	}}
}

func proposedScopes() map[string]any {
	return map[string]any{"search-empty": []any{map[string]any{"id": "search-response", "action": "mock", "method": "GET", "host": "api.example.test", "path": "/search", "status": 200, "body": `{"items":[]}`}}}
}
func plannerOutput(plan any, scopes map[string]any) map[string]any {
	result := map[string]any{"title": "Search empty result", "plan": plan, "publicExplanation": "Draft proposal from the supplied search interface; traffic and UI are not yet verified."}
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

func TestPlannerReceivesControlledPlanSchemaAndCompilesActualAuthorCalls(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	source, err := compileAuthorPlan("Search", generatedMockPlan())
	if err != nil {
		t.Fatal(err)
	}
	definition := actualQualificationDefinition(t, source)
	if len(definition.Manifest) != 1 {
		t.Fatal("controlled plan did not collect", definition)
	}
	gateway, requestBody := localMockPlanner(t, o, plannerOutput(generatedUIPlan(), nil))
	if _, err = o.PlanDraft(ctx, "w", "Verify supplied requirement", gateway); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Authoritative output JSON Schema", "AuthorPlan", "NetworkMockStateSpec", "exactly one rule is selected per request"} {
		if !strings.Contains(requestBody(), want) {
			t.Fatal("missing canonical planning contract", want)
		}
	}
	if strings.Contains(source, "inlineFlow") || strings.Contains(source, "eval(") || !strings.Contains(source, "context.ui.locator") {
		t.Fatal("plan was not compiled to ordinary SDK calls", source)
	}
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
	gateway, requestBody := localMockPlanner(t, o, plannerOutput(generatedMockPlan(), proposedScopes()))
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
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID), "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.TryDraft(ctx, "w", caseID, *draftRevision(t, o, "w", caseID), []string{"android"}, nil, "")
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
	mutate := func(change func(map[string]any)) map[string]any { p := generatedMockPlan(); change(p); return p }
	cases := []struct {
		name   string
		plan   any
		scopes map[string]any
		want   string
	}{
		{"missing-scope", generatedUIPlan(), proposedScopes(), "CASE_PLAN_MISSING_NETWORK_SCOPE"},
		{"unknown-scope", mutate(func(p map[string]any) { p["options"].(map[string]any)["network"] = map[string]any{"scope": "another"} }), proposedScopes(), "CASE_PLAN_NETWORK_SCOPE_MISSING"},
		{"missing-rule", mutate(func(p map[string]any) {
			p["steps"].([]any)[2].(map[string]any)["params"].(map[string]any)["rule"] = "absent"
		}), proposedScopes(), "CASE_PLAN_NETWORK_RULE_MISSING"},
		{"ui-obligation", mutate(func(p map[string]any) {
			p["options"].(map[string]any)["requires"].(map[string]any)["search-hit"] = "ui"
		}), proposedScopes(), "CASE_PLAN_NETWORK_CHECK_INVALID"},
		{"optional-only", mutate(func(p map[string]any) {
			p["options"].(map[string]any)["requires"].(map[string]any)["search-hit"] = map[string]any{"source": "network", "required": false}
		}), proposedScopes(), "CASE_PLAN_NETWORK_CHECK_INVALID"},
		{"no-mock", generatedMockPlan(), nil, "CASE_PLAN_NETWORK_SCOPE_MISSING"},
		{"raw-source", generatedMockFlow, proposedScopes(), "MODEL_OUTPUT_INVALID"},
		{"arbitrary-import", map[string]any{"source": "import 'node:fs'"}, nil, "MODEL_OUTPUT_INVALID"},
		{"arbitrary-call", mutate(func(p map[string]any) {
			p["steps"] = []any{map[string]any{"operation": "eval", "params": map[string]any{"source": "process.exit()"}}}
		}), proposedScopes(), "MODEL_OUTPUT_INVALID"},
		{"empty-scope", generatedMockPlan(), map[string]any{" ": []any{map[string]any{"id": "r", "action": "pass"}}}, "MODEL_OUTPUT_INVALID"},
		{"empty-rule-list", generatedMockPlan(), map[string]any{"search-empty": []any{}}, "MODEL_OUTPUT_INVALID"},
		{"unknown-rule-field", generatedMockPlan(), map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "pass", "unknown": true}}}, "MODEL_OUTPUT_INVALID"},
		{"duplicate-rule-id", generatedMockPlan(), map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "pass"}, map[string]any{"id": "r", "action": "pass"}}}, "MOCK_SCOPE_INVALID"},
		{"mock-without-status", generatedMockPlan(), map[string]any{"search-empty": []any{map[string]any{"id": "r", "action": "mock"}}}, "MOCK_SCOPE_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := verificationFixture(t)
			gateway, _ := localMockPlanner(t, o, plannerOutput(tc.plan, tc.scopes))
			_, err := o.PlanDraft(context.Background(), "w", "Search", gateway)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v want %s", err, tc.want)
			}
			rows, e := o.Store.List(context.Background(), "case_draft", "w")
			if e != nil || len(rows) != 1 {
				t.Fatal("rejected plan persisted draft", e, len(rows))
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
				output = plannerOutput(generatedMockPlan(), nil)
			case "identical":
				output = plannerOutput(generatedMockPlan(), proposedScopes())
			case "removed":
				output = plannerOutput(generatedMockPlan(), map[string]any{})
			default:
				changed := proposedScopes()
				changed["search-empty"].([]any)[0].(map[string]any)["body"] = `{"items":["changed"]}`
				output = plannerOutput(generatedMockPlan(), changed)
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
	gateway, _ := localMockPlanner(t, o, plannerOutput(generatedUIPlan(), nil))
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
		if contracts.Validate("PlannedCase", plannerOutput(generatedMockPlan(), scopes)) == nil || validateMockScopes(context.Background(), scopes) == nil {
			t.Fatal("planner/save accepted unbounded or empty scopes", scopes)
		}
	}
}
