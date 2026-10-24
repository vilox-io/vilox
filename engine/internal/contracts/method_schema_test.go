package contracts

import (
	"encoding/json"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

func TestMethodSchemasAreSelfContainedAndDoNotLeakOtherDefinitions(t *testing.T) {
	var catalog map[string]any
	if err := json.Unmarshal(schemaBytes, &catalog); err != nil {
		t.Fatal(err)
	}
	methods := catalog["x-methods"].(map[string]any)
	var before, after int
	for name := range methods {
		schema := MethodSchema(name)
		encoded, err := json.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		after += len(encoded)
		compiler := jsonschema.NewCompiler()
		compiler.UseLoader(closedSchemaLoader{})
		if err = compiler.AddResource("https://dev.vilox.engine/tool", schema); err != nil {
			t.Fatal(name, err)
		}
		if _, err = compiler.Compile("https://dev.vilox.engine/tool"); err != nil {
			t.Fatal(name, err)
		}
		schema["$defs"] = catalog["$defs"]
		encoded, _ = json.Marshal(schema)
		before += len(encoded)
	}
	if after*10 >= before {
		t.Fatal("discovery still carries unrelated protocol definitions", before, after)
	}
	list, _ := json.Marshal(MethodSchema("device.app.list"))
	if strings.Contains(string(list), "AttemptAgentAct") || strings.Contains(string(list), "NativeInput") {
		t.Fatal("app inventory contains unrelated execution schemas")
	}
	t.Logf("all method schemas: %d -> %d bytes", before, after)
}

func TestMethodSchemaCopiesPreserveValidationAndCannotMutateAnotherCaller(t *testing.T) {
	for _, value := range []map[string]any{
		{"holdId": "h", "request": map[string]any{"operationId": "action", "action": "tap", "selector": map[string]any{"id": "login"}, "timeoutMs": 1000}},
		{"holdId": "h", "request": map[string]any{"operationId": "action", "action": "tap", "selector": map[string]any{"id": "login"}, "timeoutMs": -1}},
		{"holdId": "h", "request": map[string]any{"operationId": "action", "action": "tap", "selector": map[string]any{"id": "login", "unknown": true}, "timeoutMs": 1000}},
	} {
		canonical := Validate("method:manual.action", value)
		projected := ValidateJSONSchema(MethodSchema("manual.action"), map[string]any{"params": value})
		if (canonical == nil) != (projected == nil) {
			t.Fatal(value, canonical, projected)
		}
	}
	first := MethodSchema("manual.action")
	first["$defs"].(map[string]any)["NativeActionRequest"] = false
	delete(first["properties"].(map[string]any), "params")
	second := MethodSchema("manual.action")
	if second["$defs"].(map[string]any)["NativeActionRequest"] == false || second["properties"].(map[string]any)["params"] == nil || MethodSchema("absent") != nil {
		t.Fatal("schema projections share mutable state")
	}
}
