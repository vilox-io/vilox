package agentloop

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func TestActionSchemaMatchesActionType(t *testing.T) {
	schema := ActionSchema()
	if schema["type"] != "object" || schema["additionalProperties"] != false {
		t.Fatalf("Action schema root = %#v, want closed object", schema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("Action schema properties = %#v", schema["properties"])
	}
	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("Action schema required = %#v", schema["required"])
	}

	actionType := reflect.TypeOf(Action{})
	requiredByTag := []string{}
	for index := 0; index < actionType.NumField(); index++ {
		field := actionType.Field(index)
		name, options, hasOptions := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Fatalf("Action field %s has no JSON name", field.Name)
		}
		property, exists := properties[name].(map[string]any)
		if !exists {
			t.Errorf("Action schema is missing field %q", name)
			continue
		}
		optional := hasOptions && slices.Contains(strings.Split(options, ","), "omitempty")
		if !optional {
			requiredByTag = append(requiredByTag, name)
		}
		switch field.Type {
		case reflect.TypeOf(""):
			if property["type"] != "string" {
				t.Errorf("field %q schema type = %#v, want string", name, property["type"])
			}
		case reflect.TypeOf(json.RawMessage{}):
			if property["type"] != "object" || property["additionalProperties"] != true {
				t.Errorf("field %q schema = %#v, want dynamic object", name, property)
			}
		default:
			t.Errorf("Action field %s has unsupported JSON schema mapping", field.Name)
		}
	}
	if len(properties) != actionType.NumField() {
		t.Errorf("Action schema has %d properties, Action has %d fields", len(properties), actionType.NumField())
	}
	sort.Strings(requiredByTag)
	if !slices.Equal(required, requiredByTag) {
		t.Fatalf("Action schema required = %v, want %v", required, requiredByTag)
	}

	typeProperties := properties["type"].(map[string]any)
	wantTypes := []string{ActionTool, ActionAsk, ActionDone, ActionFail, ActionWait}
	typeEnum, ok := typeProperties["enum"].([]string)
	if !ok || !slices.Equal(typeEnum, wantTypes) {
		t.Fatalf("type enum = %#v, want %v", typeProperties["enum"], wantTypes)
	}

	methodProperties := properties["method"].(map[string]any)
	methodEnum, ok := methodProperties["enum"].([]string)
	if !ok {
		t.Fatalf("method enum = %#v", methodProperties["enum"])
	}
	wantMethods := make([]string, 0, len(toolWhitelist))
	for method := range toolWhitelist {
		wantMethods = append(wantMethods, method)
	}
	sort.Strings(wantMethods)
	if !slices.Equal(methodEnum, wantMethods) {
		t.Fatalf("method enum = %v, want whitelist %v", methodEnum, wantMethods)
	}
}

func TestActionSchemaAcceptsLegalFixtures(t *testing.T) {
	schema := ActionSchema()
	fixtures := []string{
		`{"type":"tool","method":"device.observe","params":{"deviceId":"target device ID"},"text":"short public note"}`,
		`{"type":"ask","text":"question for the user","reason":"why input is required"}`,
		`{"type":"done","text":"final user-facing summary","result":{"runIds":[],"evidence":[],"summary":""}}`,
		`{"type":"fail","text":"why the task cannot continue"}`,
		`{"type":"wait","text":"what is being awaited","reason":"visible blocking condition"}`,
		`{"type":"tool","method":"app.launch","params":{}}`,
		`{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":12,"targetText":"exact visible caption"}}`,
		`{"type":"tool","method":"device.observe","params":{"visualQuestion":"specific question about pixels"}}`,
		`{"type":"tool","method":"web.click","params":{"nodeRef":4,"readback":"native"}}`,
		`{"type":"ask","text":"what the user needs to clarify"}`,
		`{"type":"wait","text":"visible blocking condition"}`,
		`{"type":"done","text":"answer with observed facts and any unverified details"}`,
		`{"type":"tool","method":"device.observe"}`,
		`{"type":"ask"}`,
		`{"type":"done"}`,
		`{"type":"fail"}`,
		`{"type":"wait"}`,
		`{"type":"tool","method":"plugin.invoke","params":{"pluginId":"demo","action":"run","input":{"nested":{"list":[1,true,null,"x"]},"count":3}}}`,
		`{"type":"done","text":"ok","result":{"summary":"done","items":[{"id":1}],"nested":{"flag":true,"empty":null},"count":2}}`,
	}
	for _, raw := range fixtures {
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatalf("fixture is not JSON: %v\n%s", err, raw)
		}
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			t.Errorf("legitimate Action rejected: %v\n%s", err, raw)
		}
		var action Action
		if err := json.Unmarshal([]byte(raw), &action); err != nil {
			t.Errorf("legitimate Action no longer decodes: %v\n%s", err, raw)
		}
	}

	for method := range toolWhitelist {
		value := map[string]any{
			"type": ActionTool, "method": method, "params": map[string]any{},
		}
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			t.Errorf("whitelisted method %q rejected by Action schema: %v", method, err)
		}
	}
}

func TestActionSchemaRejectsMalformedEnvelopes(t *testing.T) {
	schema := ActionSchema()
	cases := []struct {
		name string
		raw  string
	}{
		{name: "array root", raw: `[]`},
		{name: "missing type", raw: `{}`},
		{name: "null type", raw: `{"type":null}`},
		{name: "unknown action type", raw: `{"type":"submit"}`},
		{name: "unknown method", raw: `{"type":"tool","method":"device.explode","params":{}}`},
		{name: "numeric method", raw: `{"type":"tool","method":7}`},
		{name: "array text", raw: `{"type":"done","text":[]}`},
		{name: "boolean reason", raw: `{"type":"ask","reason":true}`},
		{name: "array params", raw: `{"type":"tool","method":"device.observe","params":[]}`},
		{name: "null params", raw: `{"type":"tool","method":"device.observe","params":null}`},
		{name: "string result", raw: `{"type":"done","result":"ok"}`},
		{name: "null result", raw: `{"type":"done","result":null}`},
		{name: "extra top-level field", raw: `{"type":"done","text":"ok","extra":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var value any
			if err := json.Unmarshal([]byte(tc.raw), &value); err != nil {
				t.Fatalf("fixture is not JSON: %v", err)
			}
			if err := contracts.ValidateJSONSchema(schema, value); err == nil {
				t.Fatalf("malformed Action accepted: %s", tc.raw)
			}
		})
	}
}
