package selector

import (
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestSelectorNthUsesCanonicalRPCNumberSemantics(t *testing.T) {
	for _, index := range []string{"-1", "-1.0", "-1e0"} {
		var selector any
		if err := contracts.DecodeJSON([]byte(`{"kind":"nth","locator":{"id":"row"},"index":`+index+`}`), &selector); err != nil {
			t.Fatal(err)
		}
		result, err := Resolve(selectorFixture(), selector)
		if err != nil || !result.Complete || len(result.Nodes) != 1 || result.Nodes[0].NodeID != "capture:3" {
			t.Fatal("actual RPC number failed canonical nth", index, result, err)
		}
	}
	for _, index := range []string{"0.5", "10001", "1e200", `"1"`} {
		var selector any
		if err := contracts.DecodeJSON([]byte(`{"kind":"nth","locator":{"id":"row"},"index":`+index+`}`), &selector); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(selectorFixture(), selector); err == nil {
			t.Fatal("noninteger or unbounded index accepted", index)
		}
	}
}

func TestSelectorTextCompilationMatchesCanonicalCharacterLimit(t *testing.T) {
	for _, text := range []string{strings.Repeat("x", 4097), strings.Repeat("猫", 4097)} {
		for _, value := range []any{text, map[string]any{"mode": "contains", "value": text}} {
			if err := Validate(map[string]any{"text": value}); err == nil {
				t.Fatal("freeze accepted text the runtime contract rejects")
			}
		}
	}
}
