package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	schemaKind "github.com/santhosh-tekuri/jsonschema/v6/kind"
	"github.com/vilox-io/vilox/engine/contracts"
)

type responseFormat struct {
	kind       string
	name       string
	schema     map[string]any
	wireSchema map[string]any
	strict     bool
	// actionEncoding marks formats whose schema carries the Action contract
	// with dynamic object fields, so the Responses request must explain the
	// serialized-object wire encoding. Other strict structured outputs never
	// speak the Action encoding contract.
	actionEncoding bool
	// decode, when set, fully validates the output inside the round trip,
	// before the defer writes usage and verdict into model.call and the call
	// recorder. A rejection therefore carries its fixed classification into
	// the same call record, and no unvalidated bytes leave the gateway.
	decode func([]byte) error
}

var jsonObjectResponseFormat = responseFormat{kind: "json_object"}

var errModelOutputInvalid = errors.New("MODEL_OUTPUT_INVALID")

func openAIResponsesProtocol() protocolAdapter {
	return protocolAdapter{
		endpointSuffix: "/responses",
		capabilities:   modelCapabilities,
		applyHeaders:   applyBearerCredential,
		buildRequest:   buildOpenAIResponsesRequest,
		decodeResponse: decodeOpenAIResponsesResponse,
		adaptOutput:    adaptOpenAIResponsesOutput,
	}
}

// decodeActionWire rejection stages. They classify which layer of the strict
// output decoding failed so the call record can say why the model output was
// rejected without exposing any model content. The values are a safe fixed
// enumeration, never derived from the output itself.
const (
	outputInvalidOuterJSON        = "outer_json"
	outputInvalidWireSchema       = "wire_schema"
	outputInvalidDynamicFieldJSON = "dynamic_field_json"
	outputInvalidInternalEncoding = "internal_encoding"
)

// Fixed outer_json causes. These come from the decoder error class only and
// never contain or derive from the model output.
const (
	outputInvalidOuterSyntax     = "syntax"
	outputInvalidOuterIncomplete = "incomplete"
	outputInvalidOuterTrailing   = "trailing"
	outputInvalidOuterType       = "type"
	outputInvalidOuterEmpty      = "empty"
	outputInvalidOuterUnknown    = "unknown"
)

// outputInvalidError carries the rejecting stage and dynamic field of
// decodeActionWire. The error text stays the bare public code, so
// FailureCode keeps returning MODEL_OUTPUT_INVALID. Expose only known
// field names to the call recorder and the session.
type outputInvalidError struct {
	stage  string
	field  string
	cause  string
	bytes  int
	offset int64
	// properties lists schema-declared property names involved in the
	// rejection (missing, unexpected or mistyped), never their values.
	properties []string
}

func (e *outputInvalidError) Error() string { return errModelOutputInvalid.Error() }
func (e *outputInvalidError) Unwrap() error { return errModelOutputInvalid }

// RejectedActionProperties reports which schema-declared properties caused a
// wire rejection. The names come from the schema's own vocabulary and the
// validator's structure, never from the model output, so the agent loop may
// identify them on manual continuation without leaking user screen content.
func RejectedActionProperties(err error) []string {
	var invalid *outputInvalidError
	if errors.As(err, &invalid) {
		return invalid.properties
	}
	return nil
}

// RejectedAction reports a decision rejected before dispatch. It excludes
// provider errors and internal encoding errors, which require separate handling.
func RejectedAction(err error) bool {
	var invalid *outputInvalidError
	if !errors.As(err, &invalid) {
		return false
	}
	switch invalid.stage {
	case outputInvalidOuterJSON, outputInvalidWireSchema, outputInvalidDynamicFieldJSON:
		return true
	}
	return false
}

// NewOutputInvalidError builds a wire-level rejection as the strict decode
// would produce it. The engine's internal packages use it to exercise the
// agent loop's rejection path in tests, where no real provider output exists.
func NewOutputInvalidError(stage string) error {
	return &outputInvalidError{stage: stage}
}

// InvalidActionField reports a rejected structured field without disclosing
// the model's output, which may contain user input.
func InvalidActionField(err error) string {
	var invalid *outputInvalidError
	if errors.As(err, &invalid) && (invalid.field == "params" || invalid.field == "result") {
		return invalid.field
	}
	return ""
}

// Responses requires closed objects. Only open-ended fields need JSON text.
const actionEncodingInstruction = `
Always include params and result. For this protocol, each is a string containing one serialized JSON object. Escape inner quotes and use the string "{}" for an unused object. For example, a result with two matches is encoded as "{\"count\":2}". Keep explanations in text.`

const actionNativeEncodingInstruction = `
Always include params and result. For this protocol, both are JSON objects, never strings. Use {} for an unused object.`

func actionTypes(properties map[string]any) []string {
	field, _ := properties["type"].(map[string]any)
	if name, ok := field["const"].(string); ok {
		return []string{name}
	}
	names, _ := field["enum"].([]string)
	return names
}

// Read the actual closed branches after strictActionWireSchema has rewritten
// open fields. A live tool has no dynamic result, while done carries facts.
func actionWireInstruction(schema map[string]any) string {
	branches, branched := schema["anyOf"].([]any)
	if !branched {
		return actionEncodingInstruction
	}
	var serialized []string
	for _, branch := range branches {
		object, _ := branch.(map[string]any)
		properties, _ := object["properties"].(map[string]any)
		for _, name := range []string{"params", "result"} {
			field, _ := properties[name].(map[string]any)
			if field["type"] == "string" {
				for _, action := range actionTypes(properties) {
					serialized = append(serialized, action+"."+name)
				}
			}
		}
	}
	if len(serialized) == 0 {
		return actionNativeEncodingInstruction
	}
	return "\nOnly " + strings.Join(serialized, ", ") + ` uses a string containing one serialized JSON object, for example "{\"count\":2}" or "{}" when empty. All other params and result fields are native JSON objects. Use {} when empty.`
}

const strictDynamicObjectHint = `JSON object serialized once as a string. Example field value: "{\"key\":\"value\"}". Use "{}" when unused.`

// nativeEncodingSuffix is the protocol-specific encoding contract the model
// must receive for an action request on a protocol whose wire keeps native
// objects. It applies only to Action json_schema formats; plain JSON
// requests never carry Action encoding rules.
func nativeEncodingSuffix(format responseFormat) string {
	if format.kind == "json_schema" && format.actionEncoding {
		return actionNativeEncodingInstruction
	}
	return ""
}

// actionResponseFormat builds the strict structured-output format shared by
// real agent actions and the decide capability probe. The supplied schema
// keeps its internal dynamic-object contract; the Responses wire form is
// derived from it.
func actionResponseFormat(schema map[string]any) responseFormat {
	return responseFormat{kind: "json_schema", name: "vilox_action", schema: schema, wireSchema: strictActionWireSchema(schema), strict: true, actionEncoding: true}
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
	if branches, ok := schema["anyOf"].([]any); ok {
		rewritten := make([]any, 0, len(branches))
		for _, branch := range branches {
			object, ok := branch.(map[string]any)
			if !ok {
				rewritten = append(rewritten, branch)
				continue
			}
			rewritten = append(rewritten, strictActionWireSchema(object))
		}
		wire := make(map[string]any, len(schema))
		for key, value := range schema {
			if key == "anyOf" {
				continue
			}
			wire[key] = value
		}
		wire["anyOf"] = rewritten
		return wire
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

// Live actions have disjoint type discriminators. Match the same branch for
// validation and conversion so that a missing tool field cannot produce a
// complaint about the encoding of a different action's result.
func actionBranch(schema map[string]any, envelope map[string]any) map[string]any {
	branches, branched := schema["anyOf"].([]any)
	if !branched || len(schema) != 1 {
		return schema
	}
	name, _ := envelope["type"].(string)
	for _, branch := range branches {
		object, _ := branch.(map[string]any)
		properties, _ := object["properties"].(map[string]any)
		if slices.Contains(actionTypes(properties), name) {
			return object
		}
	}
	return schema
}

func validateActionWireSchema(format responseFormat, envelope map[string]any) error {
	wire := format.wireSchema
	if format.actionEncoding {
		wire = actionBranch(wire, envelope)
	}
	validation := contracts.ValidateJSONSchema(wire, envelope)
	if validation == nil {
		return nil
	}
	// A native object in a dynamic field is the same value its string form
	// decodes back to, so it is repaired before the rejection is final.
	if !encodeNativeDynamicObjects(format.schema, envelope) {
		return validation
	}
	return contracts.ValidateJSONSchema(wire, envelope)
}

func decodeActionWire(output []byte, format responseFormat) ([]byte, error) {
	var envelope map[string]any
	output = bytes.TrimSpace(output)
	if err := contracts.DecodeJSON(output, &envelope); err != nil {
		invalid := &outputInvalidError{stage: outputInvalidOuterJSON, cause: outerJSONCause(err), bytes: len(output)}
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			invalid.offset = syntax.Offset
		}
		return nil, invalid
	}
	if validation := validateActionWireSchema(format, envelope); validation != nil {
		invalid := &outputInvalidError{stage: outputInvalidWireSchema}
		invalid.cause = schemaRejectionCause(validation)
		invalid.properties = schemaRejectionProperties(validation)
		return nil, invalid
	}
	if field, ok := decodeDynamicFields(format.schema, envelope); !ok {
		return nil, &outputInvalidError{stage: outputInvalidDynamicFieldJSON, field: field}
	}
	native, err := json.Marshal(envelope)
	if err != nil {
		return nil, &outputInvalidError{stage: outputInvalidInternalEncoding}
	}
	return native, nil
}

// schemaRejectionCause records only the rejected schema keyword. Instance keys,
// values and the validator's error message can contain text from the user's
// screen.
func schemaRejectionCause(err error) string {
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return "schema"
	}
	for len(failure.Causes) == 1 {
		failure = failure.Causes[0]
	}
	if len(failure.Causes) > 1 {
		return "multiple"
	}
	switch key := strings.Join(failure.ErrorKind.KeywordPath(), "/"); key {
	case "required", "additionalProperties", "type", "const", "maxItems", "minItems", "minimum", "maximum":
		return key
	}
	return "schema"
}

// schemaRejectionProperties reports the schema-declared properties involved
// in a wire rejection. Property names come from the schema vocabulary itself;
// the validator's instance values are never consulted, so nothing about the
// user's screen or the model's output can leak through this channel.
func schemaRejectionProperties(err error) []string {
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return nil
	}
	allowed := map[string]bool{
		"type": true, "method": true, "params": true,
		"text": true, "result": true, "reason": true,
	}
	involved := map[string]bool{}
	var walk func(node *jsonschema.ValidationError)
	walk = func(node *jsonschema.ValidationError) {
		switch kind := node.ErrorKind.(type) {
		case *schemaKind.Required:
			for _, name := range kind.Missing {
				if allowed[name] {
					involved["missing:"+name] = true
				}
			}
		case *schemaKind.AdditionalProperties:
			for _, name := range kind.Properties {
				if allowed[name] {
					involved["unexpected:"+name] = true
				}
			}
		case *schemaKind.Enum:
			if len(node.InstanceLocation) == 1 && allowed[node.InstanceLocation[0]] {
				involved["invalid:"+node.InstanceLocation[0]] = true
			}
		case *schemaKind.Type:
			if len(node.InstanceLocation) == 1 && allowed[node.InstanceLocation[0]] {
				involved["mistyped:"+node.InstanceLocation[0]] = true
			}
		}
		for _, cause := range node.Causes {
			walk(cause)
		}
	}
	walk(failure)
	if len(involved) == 0 {
		return nil
	}
	properties := make([]string, 0, len(involved))
	for name := range involved {
		properties = append(properties, name)
	}
	sort.Strings(properties)
	return properties
}

// outerJSONCause classifies a strict DecodeJSON failure without retaining
// or exposing any part of the model output.
func outerJSONCause(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return outputInvalidOuterSyntax
	}
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		return outputInvalidOuterType
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return outputInvalidOuterIncomplete
	}
	if errors.Is(err, io.EOF) {
		return outputInvalidOuterEmpty
	}
	if errors.Is(err, contracts.ErrJSONTrailingData) {
		return outputInvalidOuterTrailing
	}
	return outputInvalidOuterUnknown
}

// encodeNativeDynamicObjects turns an already-decoded dynamic object into the
// strict wire string. The provider schema cannot carry an open object, but the
// internal contract is that object. A native object is the same value the
// string form decodes back to. Other types stay untouched so a bad string,
// array or syntax error still fails closed.
func encodeNativeDynamicObjects(schema map[string]any, envelope map[string]any) bool {
	properties, _ := actionBranch(schema, envelope)["properties"].(map[string]any)
	changed := false
	for name, property := range properties {
		if !dynamicObjectNode(property) {
			continue
		}
		object, ok := envelope[name].(map[string]any)
		if !ok {
			continue
		}
		encoded, err := json.Marshal(object)
		if err != nil {
			continue
		}
		envelope[name] = string(encoded)
		changed = true
	}
	return changed
}

// decodeDynamicFields replaces every top-level dynamic object wire string
// with the parsed object, mirroring strictActionWireSchema, and returns the
// offending field on failure. Wire validation has already established the
// envelope shape, so failures here mean the string content is not one
// serialized object.
func decodeDynamicFields(schema map[string]any, envelope map[string]any) (string, bool) {
	properties, _ := actionBranch(schema, envelope)["properties"].(map[string]any)
	for name, property := range properties {
		if !dynamicObjectNode(property) {
			continue
		}
		raw, present := envelope[name]
		if !present {
			continue
		}
		if _, already := raw.(map[string]any); already {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return name, false
		}
		trimmed := bytes.TrimSpace([]byte(text))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return name, false
		}
		var decoded map[string]any
		if err := contracts.DecodeJSON(trimmed, &decoded); err != nil {
			return name, false
		}
		envelope[name] = decoded
	}
	return "", true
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

func buildOpenAIResponsesRequest(req providerRequest) (map[string]any, error) {
	body := openAIResponsesBody(req.config.Model, req.system, req.prompt, req.images, req.format)
	if req.config.ReasoningEffort != "" {
		body["reasoning"] = map[string]any{"effort": req.config.ReasoningEffort}
	}
	return body, nil
}

func decodeOpenAIResponsesResponse(data []byte) (providerResponse, error) {
	var wire struct {
		Model string          `json:"model"`
		Usage json.RawMessage `json:"usage"`
		openAIResponse
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return providerResponse{}, errors.New("MODEL_RESPONSE_INVALID")
	}
	response := providerResponse{
		model: wire.Model,
		usage: openAIResponsesTokenUsage(wire.Usage),
	}
	text, err := wire.openAIResponse.text()
	response.text = text
	if err != nil {
		return response, err
	}
	return response, nil
}

func adaptOpenAIResponsesOutput(text string, format responseFormat) (string, error) {
	if format.kind == "json_schema" && format.schema != nil {
		decoded, err := decodeActionWire([]byte(text), format)
		if err != nil {
			return "", err
		}
		return string(decoded), nil
	}
	return text, nil
}

// Responses uses its own wire format at the explicitly configured endpoint.
// It shares the caller's session and transport with the other protocols.
func openAIResponsesBody(model, system, prompt string, images []string, format responseFormat) map[string]any {
	if format.kind == "json_schema" && format.actionEncoding {
		system += actionWireInstruction(format.wireSchema)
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
