package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"strings"
	"testing"
)

func TestInputNthSurvivesRPCDecodingAndNativeNarrowing(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := contracts.DecodeJSON([]byte(`{"app":"dev.vilox.fixture","selector":{"kind":"nth","locator":{"enabled":true},"index":0}}`), &params); err != nil {
		t.Fatal(err)
	}
	result, err := a.Input(ctx, "w", hold.HoldID, "", "wire-nth", "tap", params, observation.ObsID)
	if err != nil || result.Receipt.Outcome != "native_settled_ok" {
		t.Fatal("RPC integer did not reach the normal admitted native operation", result, err)
	}
}

func TestSelectorNthUsesCanonicalRPCNumberSemantics(t *testing.T) {
	for _, index := range []string{"-1", "-1.0", "-1e0"} {
		var selector any
		if err := contracts.DecodeJSON([]byte(`{"kind":"nth","locator":{"id":"row"},"index":`+index+`}`), &selector); err != nil {
			t.Fatal(err)
		}
		result, err := ResolveSelector(selectorFixture(), selector)
		if err != nil || !result.Complete || len(result.Nodes) != 1 || result.Nodes[0].NodeID != "capture:3" {
			t.Fatal("actual RPC number failed canonical nth", index, result, err)
		}
	}
	for _, index := range []string{"0.5", "10001", "1e200", `"1"`} {
		var selector any
		if err := contracts.DecodeJSON([]byte(`{"kind":"nth","locator":{"id":"row"},"index":`+index+`}`), &selector); err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveSelector(selectorFixture(), selector); err == nil {
			t.Fatal("noninteger or unbounded index accepted", index)
		}
	}
}

func TestSelectorTextCompilationMatchesCanonicalCharacterLimit(t *testing.T) {
	for _, text := range []string{strings.Repeat("x", 4097), strings.Repeat("猫", 4097)} {
		for _, value := range []any{text, map[string]any{"mode": "contains", "value": text}} {
			if err := ValidateSelector(map[string]any{"text": value}); err == nil {
				t.Fatal("freeze accepted text the runtime contract rejects")
			}
		}
	}
}
