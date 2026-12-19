package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

type responseFormat struct {
	kind       string
	name       string
	schema     map[string]any
	wireSchema map[string]any
	strict     bool
}

var jsonObjectResponseFormat = responseFormat{kind: "json_object"}

var errModelOutputInvalid = errors.New("MODEL_OUTPUT_INVALID")

// strictDynamicObjectHint is the wire prompt for fields that are dynamic
// objects in the internal Action contract. OpenAI Responses strict mode
// forbids additionalProperties:true, so these fields cross the wire as JSON
// object text and are decoded back into objects before the bytes leave the
// gateway; callers and protocols other than openai-responses keep native
// objects.
const actionEncodingInstruction = "\nFor the Responses output schema, serialize the params and result objects in the examples as JSON strings. Use the string \"{}\" for an unused object."

const strictDynamicObjectHint = "Dynamic object encoded as one JSON object in a string. Emit the serialized object here, for example {\"key\":\"value\"}, or {} when unused."

// actionResponseFormat builds the strict structured-output format shared by
// real agent actions and the decide capability probe. The supplied schema
// keeps its internal dynamic-object contract; the Responses wire form is
// derived from it.
func actionResponseFormat(schema map[string]any) responseFormat {
	return responseFormat{kind: "json_schema", name: "vilox_action", schema: schema, wireSchema: strictActionWireSchema(schema), strict: true}
}

// strictActionWireSchema derives the provider-facing strict schema for the
// flat Action envelope. Every root property becomes required and the root
// object closes; dynamic object properties (params and result in the real
// schema) cannot exist in strict mode and become string fields carrying the
// serialized object. Nested shapes are passed through verbatim, so schema
// authors keep anything deeper strict-conformant themselves.
func strictActionWireSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	wire := make(map[string]any, len(schema)+2)
	for key, value := range schema {
		wire[key] = value
	}
	properties, _ := schema["properties"].(map[string]any)
	if len(properties) == 0 {
		wire["additionalProperties"] = false
		return wire
	}
	rewritten := make(map[string]any, len(properties))
	required := make([]string, 0, len(properties))
	for name, property := range properties {
		required = append(required, name)
		if dynamicObjectNode(property) {
			hint := strictDynamicObjectHint
			if object, ok := property.(map[string]any); ok {
				if description, ok := object["description"].(string); ok && description != "" {
					hint = description + " " + strictDynamicObjectHint
				}
			}
			rewritten[name] = map[string]any{"type": "string", "description": hint}
			continue
		}
		rewritten[name] = property
	}
	sort.Strings(required)
	wire["properties"] = rewritten
	wire["required"] = required
	wire["additionalProperties"] = false
	return wire
}

func dynamicObjectNode(node any) bool {
	object, ok := node.(map[string]any)
	if !ok || object["type"] != "object" {
		return false
	}
	properties, _ := object["properties"].(map[string]any)
	return object["additionalProperties"] == true && len(properties) == 0
}

// decodeActionWire returns the strict Responses output in the internal Action
// contract. The provider output must satisfy the wire schema exactly; dynamic
// object strings are then parsed back into objects, so a wire encoding error
// never reaches the agent loop as a native-object contract violation.
func decodeActionWire(output []byte, format responseFormat) ([]byte, error) {
	var envelope map[string]any
	if err := contracts.DecodeJSON(bytes.TrimSpace(output), &envelope); err != nil {
		return nil, errModelOutputInvalid
	}
	if err := contracts.ValidateJSONSchema(format.wireSchema, envelope); err != nil {
		return nil, errModelOutputInvalid
	}
	if !decodeDynamicFields(format.schema, envelope) {
		return nil, errModelOutputInvalid
	}
	native, err := json.Marshal(envelope)
	if err != nil {
		return nil, errModelOutputInvalid
	}
	return native, nil
}

// decodeDynamicFields replaces every top-level dynamic object wire string
// with the parsed object, mirroring strictActionWireSchema. Wire validation
// has already established the envelope shape, so failures here mean the
// string content is not one serialized object.
func decodeDynamicFields(schema map[string]any, envelope map[string]any) bool {
	properties, _ := schema["properties"].(map[string]any)
	for name, property := range properties {
		if !dynamicObjectNode(property) {
			continue
		}
		raw, present := envelope[name]
		if !present {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return false
		}
		trimmed := bytes.TrimSpace([]byte(text))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return false
		}
		var decoded map[string]any
		if err := contracts.DecodeJSON(trimmed, &decoded); err != nil {
			return false
		}
		envelope[name] = decoded
	}
	return true
}

func (format responseFormat) openAIResponses() map[string]any {
	if format.kind == "json_schema" {
		return map[string]any{
			"type":   "json_schema",
			"name":   format.name,
			"strict": format.strict,
			"schema": format.wireSchema,
		}
	}
	return map[string]any{"type": "json_object"}
}

// Responses uses its own wire format at the explicitly configured endpoint.
// It shares the caller's session and transport with the other protocols.
func openAIResponsesBody(model, system, prompt string, images []string, format responseFormat) map[string]any {
	if format.kind == "json_schema" {
		system += actionEncodingInstruction
	}
	parts := []any{map[string]any{"type": "input_text", "text": prompt}}
	for _, image := range images {
		parts = append(parts, map[string]any{"type": "input_image", "image_url": imageDataURL(image)})
	}
	return map[string]any{
		"model": model,
		// JSON mode validates the input messages, so the instruction belongs
		// in a developer message rather than only the instructions shortcut.
		"input": []any{
			map[string]any{"role": "developer", "content": []any{map[string]any{"type": "input_text", "text": system}}},
			map[string]any{"role": "user", "content": parts},
		},
		"store":       false,
		"tool_choice": "none",
		"text":        map[string]any{"format": format.openAIResponses()},
	}
}

func openAIResponsesTokenUsage(raw json.RawMessage) tokenUsage {
	return parseTokenUsage(raw, "input_tokens", "output_tokens")
}

type openAIResponse struct {
	Status            string          `json:"status"`
	Error             json.RawMessage `json:"error"`
	IncompleteDetails json.RawMessage `json:"incomplete_details"`
	Output            []struct {
		Type    string  `json:"type"`
		Role    string  `json:"role"`
		Status  string  `json:"status"`
		Phase   *string `json:"phase"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

func (response openAIResponse) text() (string, error) {
	if response.Status != "completed" {
		return "", errors.New("MODEL_RESPONSE_INCOMPLETE")
	}
	if len(response.Error) != 0 && string(response.Error) != "null" || len(response.IncompleteDetails) != 0 && string(response.IncompleteDetails) != "null" {
		return "", errors.New("MODEL_RESPONSE_INVALID")
	}
	// Phased Responses separate commentary from final_answer. Once a phase
	// appears, only final_answer text is returned.
	var legacyText, finalText strings.Builder
	hasExplicitPhase := false
	hasFinalAnswer := false
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || item.Status != "completed" {
			return "", errors.New("MODEL_RESPONSE_INVALID")
		}
		phase := ""
		if item.Phase != nil {
			phase = *item.Phase
			switch phase {
			case "commentary":
				hasExplicitPhase = true
			case "final_answer":
				hasExplicitPhase = true
				hasFinalAnswer = true
			default:
				return "", errors.New("MODEL_RESPONSE_INVALID")
			}
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return "", errors.New("MODEL_RESPONSE_REFUSED")
			}
			if part.Type != "output_text" {
				return "", errors.New("MODEL_RESPONSE_INVALID")
			}
			switch phase {
			case "commentary":
			case "final_answer":
				finalText.WriteString(part.Text)
			default:
				legacyText.WriteString(part.Text)
			}
		}
	}
	if hasExplicitPhase {
		if !hasFinalAnswer {
			return "", errors.New("MODEL_RESPONSE_NONFINAL")
		}
		return finalText.String(), nil
	}
	return legacyText.String(), nil
}
