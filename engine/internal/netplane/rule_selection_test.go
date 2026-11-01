package netplane

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestRuleValidationRejectsUnreachableMockAndPatch(t *testing.T) {
	base := Rule{ID: "profile", Method: "GET", Host: "api.example.test", Path: "/profile",
		Action: "mock", Status: 200, Body: `{"tier":"basic"}`, RequestHeaders: map[string]string{"Authorization": "Bearer fixture"}}
	patch := base
	patch.ID, patch.Action, patch.Status, patch.Body = "upgrade", "jsonPatch", 0, ""
	patch.JsonPatches = jsonOperations(t, `[{"op":"replace","path":"/tier","value":"premium"}]`)
	patch.Host = "API.EXAMPLE.TEST"
	patch.RequestHeaders = map[string]string{"authorization": "Bearer fixture"}
	if err := ValidateRuleSelection([]Rule{base, patch}); err == nil || !strings.Contains(err.Error(), "NETWORK_RULE_UNREACHABLE: upgrade duplicates profile") {
		t.Fatal("an unreachable response patch was accepted", err)
	}
}

func TestRequestSelectionSharesQueryAcrossBodyAdmissionAndMatching(t *testing.T) {
	rules := []Rule{
		{ID: "fallback", Action: "mock", Status: 200},
		{ID: "selected", Method: "POST", Host: "API.EXAMPLE.TEST", Path: "/search", Query: map[string]string{"q": "vilox search", "source": "fixture"}, RequestHeaders: map[string]string{"X-Fixture": "yes"}, Action: "mock", Status: 201,
			RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/keyword":"vilox"}`)}},
	}
	plan, err := compileRulePlan(t.Context(), newCaptureMemory(64<<20, 64<<20), "w", rules)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.close()
	request := httptest.NewRequest("POST", "http://api.example.test/search?q=vilox+search&source=fixture", nil)
	request.Header.Set("X-Fixture", "yes")
	match := &requestMatch{request: request}
	if !plan.needsRequestBody(match) || match.query == nil {
		t.Fatal("matching query and headers did not admit the body predicate")
	}
	// Once admitted, every candidate reads the same decoded metadata without
	// allocating another query map for each rule or each query field.
	if allocations := testing.AllocsPerRun(10, func() {
		if got := selectRule(rules, match); got == nil || got.ID != "selected" {
			t.Fatal("specific metadata rule was not selected", got)
		}
	}); allocations != 0 {
		t.Fatal("query metadata was parsed again", allocations)
	}
	scope := &rewriteScope{pool: newCaptureMemory(64<<20, 64<<20), workspace: "w"}
	defer scope.close()
	selected, err := plan.selectBody(t.Context(), match, scope, []byte(`{"keyword":"vilox","extra":true}`))
	if err != nil || selected == nil || selected.ID != "selected" {
		t.Fatal("metadata and JSON body predicates did not select one rule", selected, err)
	}
	request.Header.Set("X-Fixture", "other")
	if plan.needsRequestBody(&requestMatch{request: request}) {
		t.Fatal("mismatched header admitted a request body")
	}
}

func BenchmarkRuleQuerySelection(b *testing.B) {
	for _, count := range []int{1, 16, 64} {
		b.Run(fmt.Sprintf("rules=%d", count), func(b *testing.B) {
			rules := make([]Rule, count)
			for i := range rules {
				rules[i] = Rule{ID: fmt.Sprint(i), Path: "/search", Query: map[string]string{"q": "vilox", "source": "fixture", "page": "1"}}
			}
			request := httptest.NewRequest("GET", "http://api.example.test/search?q=vilox&source=fixture&page=1", nil)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if selectRule(rules, &requestMatch{request: request}) == nil {
					b.Fatal("query rule did not match")
				}
			}
		})
	}
}

func TestRuleValidationPreservesSpecificFallbacksAndBodyAlternatives(t *testing.T) {
	rules := []Rule{
		{ID: "fallback", Method: "POST", Path: "/login", Action: "mock", Status: 401},
		{ID: "wrong", Method: "POST", Path: "/login", Action: "mock", Status: 401, RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/password":"wrong","/username":"fixture"}`)}},
		{ID: "correct", Method: "POST", Path: "/login", Action: "mock", Status: 200, RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/password":"correct"}`)}},
	}
	if err := ValidateRules(t.Context(), rules); err != nil {
		t.Fatal("distinct alternatives must remain valid", err)
	}
	if err := ValidateRuleSelection(rules); err != nil {
		t.Fatal("distinct alternatives must remain reachable", err)
	}
	duplicate := rules[1]
	duplicate.ID = "duplicate"
	duplicate.RequestBody = &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/username": "fixture", "/password": "wrong"}`)}
	if err := ValidateRuleSelection(append(rules, duplicate)); err == nil || !strings.Contains(err.Error(), "NETWORK_RULE_UNREACHABLE") {
		t.Fatal("body field order concealed an unreachable rule", err)
	}
}

func TestRuleSelectionPrefersSpecificityAndUsesOneAction(t *testing.T) {
	request := httptest.NewRequest("GET", "http://api.example.test/profile?tier=premium", nil)
	rules := []Rule{
		{ID: "fallback", Method: "GET", Path: "/profile", Action: "pass"},
		{ID: "premium", Method: "GET", Path: "/profile", Query: map[string]string{"tier": "premium"}, Action: "mock", Status: 200},
	}
	if got := selectRule(rules, &requestMatch{request: request}); got == nil || got.ID != "premium" {
		t.Fatal("narrow rule lost to declaration order", got)
	}
	rules = append(rules, rules[1])
	rules[2].ID = "later"
	if got := selectRule(rules, &requestMatch{request: request}); got == nil || got.ID != "premium" {
		t.Fatal("equal specificity did not retain the first match", got)
	}
}
