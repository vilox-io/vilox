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
	schema := (Session{Web: &webScreen{}}).actionSchema()
	if schema["type"] != "object" || schema["additionalProperties"] != false {
		t.Fatalf("Action schema root = %#v, want closed object", schema)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf", "not", "if", "then", "else"} {
		if _, ok := schema[key]; ok {
			t.Fatalf("Action schema root must not use %s: %#v", key, schema[key])
		}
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
	allFields := []string{}
	for index := 0; index < actionType.NumField(); index++ {
		field := actionType.Field(index)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Fatalf("Action field %s has no JSON name", field.Name)
		}
		allFields = append(allFields, name)
		property, exists := properties[name].(map[string]any)
		if !exists {
			t.Errorf("Action schema is missing field %q", name)
			continue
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
	if !slices.Equal(required, allFields) {
		t.Fatalf("Action schema required = %v, want all Action fields %v", required, allFields)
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
	wantMethods := []string{""}
	for method := range toolWhitelist {
		wantMethods = append(wantMethods, method)
	}
	sort.Strings(wantMethods)
	if !slices.Equal(methodEnum, wantMethods) {
		t.Fatalf("method enum = %v, want empty string plus whitelist %v", methodEnum, wantMethods)
	}
}

func TestActionSchemaAcceptsLegalFixtures(t *testing.T) {
	schema := (Session{Web: &webScreen{}}).actionSchema()
	fixtures := []string{
		`{"type":"tool","method":"device.observe","params":{"deviceId":"target device ID"},"text":"short public note","result":{},"reason":""}`,
		`{"type":"ask","method":"","params":{},"text":"question for the user","result":{},"reason":"why input is required"}`,
		`{"type":"done","method":"","params":{},"text":"final user-facing summary","result":{"runIds":[],"evidence":[],"summary":""},"reason":""}`,
		`{"type":"fail","method":"","params":{},"text":"why the task cannot continue","result":{},"reason":""}`,
		`{"type":"wait","method":"","params":{},"text":"what is being awaited","result":{},"reason":"visible blocking condition"}`,
		`{"type":"tool","method":"app.launch","params":{},"text":"","result":{},"reason":""}`,
		`{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":12,"targetText":"exact visible caption"},"text":"","result":{},"reason":""}`,
		`{"type":"tool","method":"device.observe","params":{"visualQuestion":"specific question about pixels"},"text":"","result":{},"reason":""}`,
		`{"type":"tool","method":"web.click","params":{"nodeRef":4,"readback":"native"},"text":"","result":{},"reason":""}`,
		`{"type":"ask","method":"","params":{},"text":"what the user needs to clarify","result":{},"reason":""}`,
		`{"type":"wait","method":"","params":{},"text":"visible blocking condition","result":{},"reason":""}`,
		`{"type":"done","method":"","params":{},"text":"answer with observed facts and any unverified details","result":{},"reason":""}`,
		`{"type":"fail","method":"","params":{},"text":"","result":{},"reason":""}`,
		`{"type":"tool","method":"plugin.invoke","params":{"pluginId":"demo","action":"run","input":{"nested":{"list":[1,true,null,"x"]},"count":3}},"text":"","result":{},"reason":""}`,
		`{"type":"done","method":"","params":{},"text":"ok","result":{"summary":"done","items":[{"id":1}],"nested":{"flag":true,"empty":null},"count":2},"reason":""}`,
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
			"text": "", "result": map[string]any{}, "reason": "",
		}
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			t.Errorf("whitelisted method %q rejected by Action schema: %v", method, err)
		}
	}
}

func TestActionSchemaRejectsMalformedEnvelopes(t *testing.T) {
	schema := (Session{Web: &webScreen{}}).actionSchema()
	cases := []struct {
		name string
		raw  string
	}{
		{name: "array root", raw: `[]`},
		{name: "missing fields", raw: `{}`},
		{name: "missing type", raw: `{"method":"","params":{},"text":"","result":{},"reason":""}`},
		{name: "missing method", raw: `{"type":"done","params":{},"text":"","result":{},"reason":""}`},
		{name: "missing params", raw: `{"type":"done","method":"","text":"","result":{},"reason":""}`},
		{name: "missing text", raw: `{"type":"done","method":"","params":{},"result":{},"reason":""}`},
		{name: "missing result", raw: `{"type":"done","method":"","params":{},"text":"","reason":""}`},
		{name: "missing reason", raw: `{"type":"done","method":"","params":{},"text":"","result":{}}`},
		{name: "null type", raw: `{"type":null,"method":"","params":{},"text":"","result":{},"reason":""}`},
		{name: "numeric type", raw: `{"type":7,"method":"","params":{},"text":"","result":{},"reason":""}`},
		{name: "unknown action type", raw: `{"type":"submit","method":"","params":{},"text":"","result":{},"reason":""}`},
		{name: "null method", raw: `{"type":"done","method":null,"params":{},"text":"","result":{},"reason":""}`},
		{name: "unknown method", raw: `{"type":"tool","method":"device.explode","params":{},"text":"","result":{},"reason":""}`},
		{name: "numeric method", raw: `{"type":"tool","method":7,"params":{},"text":"","result":{},"reason":""}`},
		{name: "whitespace method", raw: `{"type":"tool","method":"   ","params":{},"text":"","result":{},"reason":""}`},
		{name: "padded known method", raw: `{"type":"tool","method":" device.observe ","params":{},"text":"","result":{},"reason":""}`},
		{name: "array text", raw: `{"type":"done","method":"","params":{},"text":[],"result":{},"reason":""}`},
		{name: "boolean reason", raw: `{"type":"ask","method":"","params":{},"text":"","result":{},"reason":true}`},
		{name: "array params", raw: `{"type":"tool","method":"device.observe","params":[],"text":"","result":{},"reason":""}`},
		{name: "null params", raw: `{"type":"tool","method":"device.observe","params":null,"text":"","result":{},"reason":""}`},
		{name: "string params", raw: `{"type":"tool","method":"device.observe","params":"value","text":"","result":{},"reason":""}`},
		{name: "boolean params", raw: `{"type":"tool","method":"device.observe","params":true,"text":"","result":{},"reason":""}`},
		{name: "string result", raw: `{"type":"done","method":"","params":{},"text":"","result":"ok","reason":""}`},
		{name: "null result", raw: `{"type":"done","method":"","params":{},"text":"","result":null,"reason":""}`},
		{name: "extra top-level field", raw: `{"type":"done","method":"","params":{},"text":"ok","result":{},"reason":"","extra":true}`},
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

func TestLiveActionSchemaRejectsEmptyToolMethod(t *testing.T) {
	schema := (Session{LiveOnly: true}).actionSchema()
	if _, ok := schema["anyOf"].([]any); !ok {
		t.Fatalf("live schema = %#v, want anyOf branches", schema["anyOf"])
	}
	accept := []string{
		`{"type":"tool","method":"device.observe","params":{},"text":"","result":{},"reason":""}`,
		`{"type":"done","method":"","params":{},"text":"finished","result":{},"reason":""}`,
	}
	reject := []string{
		`{"type":"tool","method":"","params":{},"text":"","result":{},"reason":""}`,
		`{"type":"done","method":"device.observe","params":{},"text":"finished","result":{},"reason":""}`,
	}
	for _, raw := range accept {
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			t.Errorf("live action rejected: %v\n%s", err, raw)
		}
	}
	for _, raw := range reject {
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		if err := contracts.ValidateJSONSchema(schema, value); err == nil {
			t.Errorf("live action accepted: %s", raw)
		}
	}
}

func TestLiveToolResultIsClosedEmptyObject(t *testing.T) {
	schema := (Session{LiveOnly: true}).actionSchema()
	branches, _ := schema["anyOf"].([]any)
	if len(branches) != 4 {
		t.Fatalf("branches = %d, want tool, ask, done and idle", len(branches))
	}
	toolResult := branches[0].(map[string]any)["properties"].(map[string]any)["result"].(map[string]any)
	if toolResult["additionalProperties"] != false || len(toolResult["properties"].(map[string]any)) != 0 {
		t.Fatalf("tool result = %#v, want a closed empty object", toolResult)
	}
	doneResult := branches[2].(map[string]any)["properties"].(map[string]any)["result"].(map[string]any)
	if doneResult["additionalProperties"] != true {
		t.Fatalf("done result = %#v, want an open object", doneResult)
	}
	var extra any
	if err := json.Unmarshal([]byte(`{"type":"tool","method":"device.observe","params":{},"text":"","result":{"count":1},"reason":""}`), &extra); err != nil {
		t.Fatal(err)
	}
	if err := contracts.ValidateJSONSchema(schema, extra); err == nil {
		t.Fatal("tool result facts were accepted")
	}
	var done any
	if err := json.Unmarshal([]byte(`{"type":"done","method":"","params":{},"text":"finished","result":{"phase":"ready","targetHits":1},"reason":""}`), &done); err != nil {
		t.Fatal(err)
	}
	if err := contracts.ValidateJSONSchema(schema, done); err != nil {
		t.Fatalf("done facts rejected: %v", err)
	}
	var ask any
	if err := json.Unmarshal([]byte(`{"type":"ask","method":"","params":{},"text":"need the field","result":{"localInputNodeRef":7},"reason":""}`), &ask); err != nil {
		t.Fatal(err)
	}
	if err := contracts.ValidateJSONSchema(schema, ask); err != nil {
		t.Fatalf("local input ask rejected: %v", err)
	}
}
