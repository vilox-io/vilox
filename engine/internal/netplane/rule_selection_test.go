package netplane

import (
	"encoding/json"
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
	if got := selectRule(rules, request); got == nil || got.ID != "premium" {
		t.Fatal("narrow rule lost to declaration order", got)
	}
	rules = append(rules, rules[1])
	rules[2].ID = "later"
	if got := selectRule(rules, request); got == nil || got.ID != "premium" {
		t.Fatal("equal specificity did not retain the first match", got)
	}
}
