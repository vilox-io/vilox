package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"strings"
	"testing"
)

func TestExecutedAssertionProtocolFactsDoNotExemptBusinessOracle(t *testing.T) {
	keys := NewMemoryKeys()
	w := workspacePolicy("assertion-privacy")
	w.Policy["secretRefs"] = []string{"keychain:vilox/business", "keychain:vilox/state", "keychain:vilox/matcher", "keychain:vilox/hash"}
	hash := strings.Repeat("a", 64)
	for key, value := range map[string]string{"business": "author-private-value", "state": "available", "matcher": "text", "hash": hash} {
		if err := keys.Set("secret/"+key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	a := contracts.ExecutedCheckAssertion{State: "available", PrivacyFingerprint: hash, UI: &contracts.ExecutedUIAssertion{Selector: map[string]any{"id": "author-private-value"}, Matcher: "text", Expected: "author-private-value"}}
	value := pc.RedactValue(a).(map[string]any)
	ui := value["ui"].(map[string]any)
	if value["state"] != "available" || value["privacyFingerprint"] != hash || ui["matcher"] != "text" {
		t.Fatal("protocol facts changed", value)
	}
	if ui["expected"] != "[redacted]" || ui["selector"].(map[string]any)["id"] != "[redacted]" {
		t.Fatal("business oracle bypassed redaction", ui)
	}
	for _, assertion := range []contracts.ExecutedCheckAssertion{
		{State: "available", PrivacyFingerprint: hash, Backend: &contracts.ExecutedBackendAssertion{Path: "/author-private-value", Expected: map[string]any{"private": "author-private-value"}}},
		{State: "available", PrivacyFingerprint: hash, Visual: &contracts.ExecutedVisualAssertion{Baseline: "author-private-value", EvidenceID: "author-private-value", Hash: hash}},
		{State: "available", PrivacyFingerprint: hash, Web: &contracts.ExecutedWebAssertion{ContextID: "author-private-value", Matcher: "text", Expected: "author-private-value", Negated: true, Selector: contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: "author-private-value"}}}}},
		{State: "unavailable", Reason: "privacy_redacted"},
	} {
		v := pc.RedactValue(assertion).(map[string]any)
		if err := contracts.Validate("ExecutedCheckAssertion", v); err != nil {
			t.Fatal("redaction corrupted assertion structure", v, err)
		}
		if visual, ok := v["visual"].(map[string]any); ok && (visual["hash"] != hash || visual["evidenceId"] != "author-private-value" || visual["baseline"] != "[redacted]") {
			t.Fatal("visual identity/business fields mixed", visual)
		}
		if web, ok := v["web"].(map[string]any); ok && (web["negated"] != true || web["matcher"] != "text" || web["expected"] != "[redacted]") {
			t.Fatal("negation changed", web)
		}
	}
	spoof := pc.RedactValue(map[string]any{"state": "available", "hash": hash, "matcher": "text"})
	encoded, _ := json.Marshal(spoof)
	if strings.Contains(string(encoded), hash) || strings.Contains(string(encoded), `"available"`) || strings.Contains(string(encoded), `"text"`) {
		t.Fatal("untyped map acquired protocol exemptions", string(encoded))
	}
}
