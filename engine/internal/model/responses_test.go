package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestWireSchemaRejectionReportsDeclaredProperties(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string"},
			"method": map[string]any{"type": "string"},
			"params": map[string]any{"type": "object", "additionalProperties": true},
			"text":   map[string]any{"type": "string"},
			"result": map[string]any{"type": "object", "additionalProperties": true},
			"reason": map[string]any{"type": "string"},
		},
		"required":             []string{"type", "method", "params", "text", "result", "reason"},
		"additionalProperties": false,
	}
	format := actionResponseFormat(schema)

	// Missing method, params and result: the repair feedback must name the
	// declared fields without consulting any output content.
	_, err := decodeActionWire([]byte(`{"type":"done","text":"x","reason":""}`), format)
	if err == nil {
		t.Fatal("incomplete envelope was accepted")
	}
	properties := RejectedActionProperties(err)
	joined := strings.Join(properties, ",")
	for _, want := range []string{"missing:method", "missing:params", "missing:result"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("properties = %v, want %s", properties, want)
		}
	}
	for _, forbidden := range []string{"x", "done"} {
		for _, property := range properties {
			if strings.Contains(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(property, "missing:"), "unexpected:"), "mistyped:"), forbidden) {
				t.Fatalf("output content leaked into properties: %v", properties)
			}
		}
	}

	// A wrong-typed declared field is reported by its own name.
	_, err = decodeActionWire([]byte(`{"type":"done","method":"","params":{},"text":"","result":{},"reason":""}`), format)
	if err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}

	// No properties are reported for outer JSON failures.
	if _, err := decodeActionWire([]byte(`{"type":`), format); err == nil {
		t.Fatal("broken outer JSON was accepted")
	} else if got := RejectedActionProperties(err); len(got) != 0 {
		t.Fatalf("outer JSON properties = %v, want none", got)
	}
}

func TestOpenAIResponsesBodyJSONMode(t *testing.T) {
	cases := []struct {
		name  string
		model string
		text  string
		image string
	}{
		{name: "text only", model: "responses-model", text: "decide now"},
		{name: "text and image", model: "responses-model", text: "inspect screen", image: "YWJj"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			images := []string{}
			if tc.image != "" {
				images = append(images, tc.image)
			}
			body := openAIResponsesBody(tc.model, "json instructions", tc.text, images, jsonObjectResponseFormat)

			if body["model"] != tc.model || body["store"] != false || body["tool_choice"] != "none" {
				t.Fatalf("unexpected Responses envelope: %#v", body)
			}
			text, ok := body["text"].(map[string]any)
			if !ok {
				t.Fatalf("text = %#v, want object", body["text"])
			}
			format, ok := text["format"].(map[string]any)
			if !ok || format["type"] != "json_object" {
				t.Fatalf("text.format = %#v, want json_object", text["format"])
			}
			if len(format) != 1 {
				t.Fatalf("text.format = %#v, want only type", format)
			}
			if _, ok := body["response_format"]; ok {
				t.Fatalf("Responses request used chat-completions response_format: %#v", body)
			}

			input, ok := body["input"].([]any)
			if !ok || len(input) != 2 {
				t.Fatalf("input = %#v, want two messages", body["input"])
			}
			systemMessage, ok := input[0].(map[string]any)
			if !ok {
				t.Fatalf("system input = %#v", input[0])
			}
			systemParts, ok := systemMessage["content"].([]any)
			if !ok || len(systemParts) != 1 {
				t.Fatalf("system content = %#v", systemMessage["content"])
			}
			systemPart, ok := systemParts[0].(map[string]any)
			if !ok || systemPart["type"] != "input_text" || systemPart["text"] != "json instructions" {
				t.Fatalf("system part = %#v", systemParts[0])
			}
			user, ok := input[1].(map[string]any)
			if !ok {
				t.Fatalf("user input = %#v", input[1])
			}
			parts, ok := user["content"].([]any)
			if !ok || len(parts) != 1+len(images) {
				t.Fatalf("user content = %#v, want %d parts", user["content"], 1+len(images))
			}
			first, ok := parts[0].(map[string]any)
			if !ok || first["type"] != "input_text" || first["text"] != tc.text {
				t.Fatalf("first user part = %#v", parts[0])
			}
			if len(images) == 1 {
				imagePart, ok := parts[1].(map[string]any)
				if !ok || imagePart["type"] != "input_image" || imagePart["image_url"] != imageDataURL(tc.image) {
					t.Fatalf("image part = %#v", parts[1])
				}
			}
		})
	}
}

func openAIResponsesTextFormat(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	text, ok := body["text"].(map[string]any)
	if !ok {
		t.Fatalf("text = %#v, want object", body["text"])
	}
	format, ok := text["format"].(map[string]any)
	if !ok {
		t.Fatalf("text.format = %#v, want object", text["format"])
	}
	return format
}

func TestOpenAIResponsesBodyActionSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type": map[string]any{"type": "string", "enum": []string{"tool", "done"}},
			"params": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
			},
		},
		"required":             []string{"type"},
		"additionalProperties": false,
	}
	body := openAIResponsesBody("responses-model", "json instructions", "decide now", []string{"YWJj"}, actionResponseFormat(schema))

	if body["model"] != "responses-model" || body["store"] != false || body["tool_choice"] != "none" {
		t.Fatalf("unexpected Responses envelope: %#v", body)
	}
	format := openAIResponsesTextFormat(t, body)
	if format["type"] != "json_schema" || format["name"] != "vilox_action" || format["strict"] != true {
		t.Fatalf("text.format = %#v, want strict vilox_action json_schema", format)
	}
	wantSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "enum": []string{"tool", "done"}},
			"params": map[string]any{"type": "string", "description": strictDynamicObjectHint},
		},
		"required":             []string{"params", "type"},
		"additionalProperties": false,
	}
	if !reflect.DeepEqual(format["schema"], wantSchema) {
		t.Fatalf("text.format.schema = %#v, want wire schema %#v", format["schema"], wantSchema)
	}
	if reflect.DeepEqual(format["schema"], schema) {
		t.Fatalf("text.format.schema kept the internal schema with an open object: %#v", format["schema"])
	}
	if _, ok := body["response_format"]; ok {
		t.Fatalf("Responses request used chat-completions response_format: %#v", body)
	}

	input, ok := body["input"].([]any)
	if !ok || len(input) != 2 {
		t.Fatalf("input = %#v, want two messages", body["input"])
	}
	systemMessage, _ := input[0].(map[string]any)
	if systemMessage["role"] != "developer" {
		t.Fatalf("system role = %#v, want developer", systemMessage["role"])
	}
	systemParts, _ := systemMessage["content"].([]any)
	systemPart, _ := systemParts[0].(map[string]any)
	if systemPart["type"] != "input_text" || systemPart["text"] != "json instructions"+actionEncodingInstruction {
		t.Fatalf("system part = %#v", systemPart)
	}
	user, _ := input[1].(map[string]any)
	parts, _ := user["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("user content = %#v, want prompt and image", user["content"])
	}
	promptPart, _ := parts[0].(map[string]any)
	imagePart, _ := parts[1].(map[string]any)
	if promptPart["type"] != "input_text" || promptPart["text"] != "decide now" {
		t.Fatalf("prompt part = %#v", promptPart)
	}
	if imagePart["type"] != "input_image" || imagePart["image_url"] != imageDataURL("YWJj") {
		t.Fatalf("image part = %#v", imagePart)
	}
}

func decodeOpenAIResponse(t *testing.T, raw string) openAIResponse {
	t.Helper()
	var response openAIResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatalf("decode openAIResponse: %v", err)
	}
	return response
}

func TestOpenAIResponseText(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{
			name: "reasoning followed by final answer",
			raw: `{"status":"completed","output":[
				{"type":"reasoning","content":[]},
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"ok\":true}"}
				]}
			]}`,
			want: `{"ok":true}`,
		},
		{
			name: "commentary ignored before final answer",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[
					{"type":"output_text","text":"Inspecting the current screen."}
				]},
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "unphased message ignored once response has phase",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","content":[
					{"type":"output_text","text":"legacy output"}
				]},
				{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[
					{"type":"output_text","text":"Working."}
				]},
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "commentary only",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[
					{"type":"output_text","text":"Still thinking."}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_NONFINAL",
		},
		{
			name: "commentary and unphased message without final answer",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[
					{"type":"output_text","text":"Working."}
				]},
				{"type":"message","role":"assistant","status":"completed","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_NONFINAL",
		},
		{
			name: "unknown explicit phase",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"analysis","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "empty explicit phase",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "missing phase preserves concatenation",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","content":[
					{"type":"output_text","text":"{\"action\":"}
				]},
				{"type":"message","role":"assistant","status":"completed","content":[
					{"type":"output_text","text":"\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "null phase preserves legacy behavior",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":null,"content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "multiple output text parts in final answer",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":"},
					{"type":"output_text","text":"\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "multiple final answer messages concatenate",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":"}
				]},
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"\"wait\"}"}
				]}
			]}`,
			want: `{"action":"wait"}`,
		},
		{
			name: "refusal in final answer",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"refusal","text":"cannot comply"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_REFUSED",
		},
		{
			name: "refusal in commentary",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[
					{"type":"refusal","text":"cannot comply"}
				]},
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_REFUSED",
		},
		{
			name: "incomplete top level status",
			raw: `{"status":"incomplete","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INCOMPLETE",
		},
		{
			name: "error field",
			raw: `{"status":"completed","error":{"message":"failed"},"output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "incomplete details field",
			raw: `{"status":"completed","incomplete_details":{"reason":"max_output_tokens"},"output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "function call item",
			raw: `{"status":"completed","output":[
				{"type":"function_call","call_id":"call_1","name":"tap","arguments":"{}"}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "unknown output item",
			raw: `{"status":"completed","output":[
				{"type":"web_search_call","status":"completed"}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "incomplete assistant message",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"incomplete","phase":"final_answer","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "non assistant message",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"user","status":"completed","content":[
					{"type":"output_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "unknown content part",
			raw: `{"status":"completed","output":[
				{"type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[
					{"type":"input_text","text":"{\"action\":\"wait\"}"}
				]}
			]}`,
			wantErr: "MODEL_RESPONSE_INVALID",
		},
		{
			name: "empty output",
			raw:  `{"status":"completed","output":[]}`,
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeOpenAIResponse(t, tc.raw).text()
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("text() error = %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("text() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("text() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStrictWireRewritesBranchedResult(t *testing.T) {
	schema := map[string]any{
		"anyOf": []any{
			map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type":   map[string]any{"type": "string", "const": "tool"},
					"params": map[string]any{"anyOf": []any{map[string]any{"type": "object", "additionalProperties": false}}},
					"result": map[string]any{"type": "object", "additionalProperties": true},
				},
				"required":             []string{"type", "params", "result"},
				"additionalProperties": false,
			},
		},
	}
	wire := strictActionWireSchema(schema)
	branches := wire["anyOf"].([]any)
	properties := branches[0].(map[string]any)["properties"].(map[string]any)
	result := properties["result"].(map[string]any)
	if result["type"] != "string" {
		t.Fatalf("branched result = %#v, want string on the wire", result)
	}
	if properties["params"].(map[string]any)["anyOf"] == nil {
		t.Fatalf("branched params lost anyOf: %#v", properties["params"])
	}
	format := actionResponseFormat(schema)
	if !strings.Contains(actionWireInstruction(format.wireSchema), "tool.result") {
		t.Fatal("branched result encoding missing from instructions")
	}
	envelope := map[string]any{"type": "tool", "params": map[string]any{}, "result": "{}"}
	if field, ok := decodeDynamicFields(schema, envelope); !ok || field != "" {
		t.Fatalf("decode branched result field=%s ok=%v", field, ok)
	}
	if _, ok := envelope["result"].(map[string]any); !ok {
		t.Fatalf("decoded result = %#v, want object", envelope["result"])
	}
}

func TestDecodeActionWireAcceptsNativeResultObject(t *testing.T) {
	schema := map[string]any{
		"anyOf": []any{
			map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type":   map[string]any{"type": "string", "const": "tool"},
					"params": map[string]any{"anyOf": []any{map[string]any{"type": "object", "additionalProperties": false}}},
					"result": map[string]any{"type": "object", "additionalProperties": true},
				},
				"required":             []string{"type", "params", "result"},
				"additionalProperties": false,
			},
		},
	}
	format := actionResponseFormat(schema)
	native, err := decodeActionWire([]byte(`{"type":"tool","params":{},"result":{"count":2}}`), format)
	if err != nil {
		t.Fatalf("native result object: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(native, &decoded); err != nil {
		t.Fatal(err)
	}
	result, _ := decoded["result"].(map[string]any)
	if result["count"] != float64(2) {
		t.Fatalf("result = %#v", decoded["result"])
	}
	if _, err := decodeActionWire([]byte(`{"type":"tool","params":{},"result":["nope"]}`), format); err == nil {
		t.Fatal("result array was accepted")
	}
}

func TestLiveToolResultObjectNeedsNoString(t *testing.T) {
	schema := map[string]any{
		"anyOf": []any{
			map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type":   map[string]any{"type": "string", "const": "tool"},
					"method": map[string]any{"type": "string", "enum": []string{"device.act"}},
					"params": map[string]any{"anyOf": []any{map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}},
					"text":   map[string]any{"type": "string"},
					"result": map[string]any{"type": "object", "properties": map[string]any{}, "required": []string{}, "additionalProperties": false},
					"reason": map[string]any{"type": "string"},
				},
				"required":             []string{"type", "method", "params", "text", "result", "reason"},
				"additionalProperties": false,
			},
		},
	}
	format := actionResponseFormat(schema)
	wireBranches := format.wireSchema["anyOf"].([]any)
	wireResult := wireBranches[0].(map[string]any)["properties"].(map[string]any)["result"].(map[string]any)
	if wireResult["type"] != "object" {
		t.Fatalf("tool result wire = %#v, want a native object", wireResult)
	}
	native, err := decodeActionWire([]byte(`{"type":"tool","method":"device.act","params":{},"text":"","result":{},"reason":""}`), format)
	if err != nil {
		t.Fatalf("empty tool result: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(native, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["result"].(map[string]any); !ok {
		t.Fatalf("result = %#v, want object", decoded["result"])
	}
	if _, err := decodeActionWire([]byte(`{"type":"tool","method":"device.act","params":{},"text":"","result":"{}","reason":""}`), format); err == nil {
		t.Fatal("stringified tool result was accepted")
	} else if !RejectedAction(err) || InvalidActionField(err) != "" {
		t.Fatalf("stringified result error = %v", err)
	}
	if _, err := decodeActionWire([]byte(`{"type":"tool","result":}`), format); err == nil {
		t.Fatal("broken outer JSON was accepted")
	} else {
		var invalid *outputInvalidError
		if !errors.As(err, &invalid) || invalid.stage != outputInvalidOuterJSON || invalid.cause != outputInvalidOuterSyntax {
			t.Fatalf("syntax error = %#v", err)
		}
	}
}
