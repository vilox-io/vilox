package contracts

import (
	"encoding/json"
	"testing"
)

func TestDefinitionSchemaMatchesMockValidationAndOwnsItsBytes(t *testing.T) {
	raw := DefinitionSchema("PlannedCase")
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	defs := schema["$defs"].(map[string]any)
	for _, name := range []string{"PlannedCase", "NetworkRule", "NetworkMockStateSpec", "NetworkMockResponse"} {
		if defs[name] == nil {
			t.Fatalf("missing reachable definition %s", name)
		}
	}
	if defs["Workspace"] != nil {
		t.Fatal("unrelated product schema was copied into the model contract")
	}
	value := map[string]any{
		"title": "Stateful search", "publicExplanation": "Draft only.",
		"plan": map[string]any{"options": map[string]any{"requires": map[string]any{}}, "setup": []any{}, "steps": []any{}, "cleanup": []any{}},
		"mockScopes": map[string]any{"search": []any{
			map[string]any{"id": "login", "action": "pass", "method": "POST", "path": "/login"},
			map[string]any{"id": "search", "action": "mock", "method": "GET", "path": "/search", "state": map[string]any{
				"sequence": []any{map[string]any{"count": 1, "response": map[string]any{"status": 503, "headers": map[string]any{"Content-Type": []any{"application/json"}}, "body": `{}`}}}, "exhaustion": "failClosed",
			}},
		}},
	}
	if err := ValidateJSONSchema(schema, value); err != nil {
		t.Fatal(err)
	}
	if err := Validate("PlannedCase", value); err != nil {
		t.Fatal(err)
	}
	rules := value["mockScopes"].(map[string]any)["search"].([]any)
	rules[0].(map[string]any)["action"] = "passthrough"
	if ValidateJSONSchema(schema, value) == nil || Validate("PlannedCase", value) == nil {
		t.Fatal("a noncanonical action was accepted")
	}
	raw[0] = '!'
	if !json.Valid(DefinitionSchema("PlannedCase")) {
		t.Fatal("a caller mutated the shared schema")
	}
	if DefinitionSchema("AbsentDefinition") != nil {
		t.Fatal("unknown definition acquired an invented schema")
	}
}
