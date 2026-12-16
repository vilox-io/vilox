package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
)

var errActionUIInvalid = errors.New("PLUGIN_ACTION_UI_INVALID")

type actionUIInputSchema struct {
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
}

type actionUIPropertySchema struct {
	Type     string          `json:"type"`
	Enum     json.RawMessage `json:"enum"`
	ReadOnly bool            `json:"readOnly"`
}

func validateActionUI(action Action) error {
	ui := action.UI
	if ui == nil {
		return nil
	}
	if err := validateActionUIPlacements(ui.Placements); err != nil {
		return err
	}
	input, err := parseActionUIInput(action.Input)
	if err != nil {
		return err
	}
	required, err := validateActionUIRequired(input)
	if err != nil {
		return err
	}

	autoFilled := actionUIAutoFilledFields(action, input)
	injected := actionUIInjectedFields(action, autoFilled)
	fields := make(map[string]bool, len(ui.Fields))
	for _, field := range ui.Fields {
		if field.Key == "" || field.Label == "" || fields[field.Key] {
			return errActionUIInvalid
		}
		fields[field.Key] = true
		if injected[field.Key] {
			return errActionUIInvalid
		}
		raw, ok := input.Properties[field.Key]
		if !ok {
			return errActionUIInvalid
		}
		property, err := parseActionUIProperty(raw)
		if err != nil || property.ReadOnly {
			return errActionUIInvalid
		}
		if !actionUIControlMatches(field.Control, property.Type) {
			return errActionUIInvalid
		}
		if err := validateActionUIPropertyEnum(property, field.Control); err != nil {
			return err
		}
		if err := validateActionUISource(field.Source, property.Type); err != nil {
			return err
		}
	}
	for key := range required {
		if !fields[key] && !autoFilled[key] {
			return errActionUIInvalid
		}
	}
	if ui.ResultKey != "" {
		if err := validateActionUIResultKey(ui.ResultKey, action.Output); err != nil {
			return err
		}
	}
	return nil
}

func validateActionUIPlacements(placements []string) error {
	if len(placements) == 0 {
		return errActionUIInvalid
	}
	seen := make(map[string]bool, len(placements))
	for _, placement := range placements {
		switch placement {
		case "page", "run.failure", "run.detail", "network.flow", "settings", "conversation":
		default:
			return errActionUIInvalid
		}
		if seen[placement] {
			return errActionUIInvalid
		}
		seen[placement] = true
	}
	return nil
}

func parseActionUIInput(raw json.RawMessage) (actionUIInputSchema, error) {
	if len(raw) == 0 {
		return actionUIInputSchema{}, nil
	}
	var input actionUIInputSchema
	if err := json.Unmarshal(raw, &input); err != nil {
		return actionUIInputSchema{}, errActionUIInvalid
	}
	return input, nil
}

func validateActionUIRequired(input actionUIInputSchema) (map[string]bool, error) {
	required := make(map[string]bool, len(input.Required))
	for _, key := range input.Required {
		if key == "" || required[key] {
			return nil, errActionUIInvalid
		}
		if _, ok := input.Properties[key]; !ok {
			return nil, errActionUIInvalid
		}
		required[key] = true
	}
	return required, nil
}

func actionUIAutoFilledFields(action Action, input actionUIInputSchema) map[string]bool {
	filled := make(map[string]bool)
	if _, ok := input.Properties["device"]; ok {
		filled["device"] = true
	}
	for _, resource := range action.ResourceInputs {
		if resource.Accepts == "protobuf-descriptor-set" {
			filled["descriptorBase64"] = true
		}
	}
	return filled
}

func actionUIInjectedFields(action Action, autoFilled map[string]bool) map[string]bool {
	injected := make(map[string]bool, len(autoFilled)+1)
	for key := range autoFilled {
		injected[key] = true
	}
	if len(action.DeviceEndpoints) > 0 {
		injected["endpoints"] = true
	}
	return injected
}

func parseActionUIProperty(raw json.RawMessage) (actionUIPropertySchema, error) {
	var property actionUIPropertySchema
	if err := json.Unmarshal(raw, &property); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return actionUIPropertySchema{}, errActionUIInvalid
	}
	return property, nil
}

func actionUIControlMatches(control, propertyType string) bool {
	switch control {
	case "json":
		return propertyType == "" || propertyType == "object" || propertyType == "array"
	case "text", "textarea":
		return propertyType == "string"
	case "number":
		return propertyType == "integer" || propertyType == "number"
	case "checkbox":
		return propertyType == "boolean"
	case "select":
		switch propertyType {
		case "string", "integer", "number", "boolean":
			return true
		}
	}
	return false
}

func validateActionUIPropertyEnum(property actionUIPropertySchema, control string) error {
	if len(property.Enum) == 0 {
		if control == "select" {
			return errActionUIInvalid
		}
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(property.Enum))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return errActionUIInvalid
	}
	values, ok := decoded.([]any)
	if !ok || len(values) == 0 {
		return errActionUIInvalid
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		key, err := actionUIEnumValueKey(value, property.Type)
		if err != nil || seen[key] {
			return errActionUIInvalid
		}
		seen[key] = true
	}
	return nil
}

func actionUIEnumValueKey(value any, propertyType string) (string, error) {
	switch typed := value.(type) {
	case string:
		if propertyType != "string" {
			return "", errActionUIInvalid
		}
		return "s:" + typed, nil
	case bool:
		if propertyType != "boolean" {
			return "", errActionUIInvalid
		}
		if typed {
			return "b:1", nil
		}
		return "b:0", nil
	case json.Number:
		if propertyType != "integer" && propertyType != "number" {
			return "", errActionUIInvalid
		}
		number, ok := new(big.Rat).SetString(typed.String())
		if !ok || propertyType == "integer" && !number.IsInt() {
			return "", errActionUIInvalid
		}
		return "n:" + number.RatString(), nil
	default:
		return "", errActionUIInvalid
	}
}

func validateActionUISource(source, propertyType string) error {
	if source == "" {
		return nil
	}
	expected := ""
	switch source {
	case "version", "platform", "deviceKind", "runId", "caseTitle", "errorCode", "method", "host":
		expected = "string"
	case "step", "statusCode":
		expected = "integer"
	default:
		return errActionUIInvalid
	}
	if propertyType != expected {
		return errActionUIInvalid
	}
	return nil
}

func validateActionUIResultKey(key string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return errActionUIInvalid
	}
	var output struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &output); err != nil {
		return errActionUIInvalid
	}
	rawProperty, ok := output.Properties[key]
	if !ok {
		return errActionUIInvalid
	}
	var property struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(rawProperty, &property); err != nil || property.Type != "string" {
		return errActionUIInvalid
	}
	return nil
}
