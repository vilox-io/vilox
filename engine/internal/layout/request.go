// Package layout evaluates deterministic layout assertions and snapshot
// comparisons against one captured observation. It performs no frame capture,
// file access, evidence persistence, or scheduling.
package layout

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vilox-io/vilox/engine/contracts"
)

type Padding struct {
	Left   float64
	Right  float64
	Top    float64
	Bottom float64
}

type RuleRequest struct {
	Type       string
	ID         string
	Selector   any
	Container  any
	Other      any
	Others     []any
	Padding    *Padding
	Edge       string
	MinGap     *float64
	MaxGap     *float64
	Tolerance  *float64
	AllVisible *bool
	MinWidth   *float64
	MinHeight  *float64
	Min        *int
	Max        *int
	Exact      *int
}

type Request struct {
	ObligationID         string
	Root                 any
	Rules                []RuleRequest
	Snapshot             json.RawMessage
	ExpectedSnapshotPath string
	IgnoreSelectors      []any
	IgnoreTextSelectors  []any
	CoordinateSpace      string
	Tolerance            float64
	CompareText          *bool
	StrictOrder          bool
	SiblingOrder         bool
	MaxExtraNodes        int
	MaxMissingNodes      int
}

func DecodeRequest(params map[string]any) (Request, error) {
	out := Request{}
	if id, ok := params["obligationId"].(string); ok {
		out.ObligationID = id
	}
	if out.ObligationID == "" {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:obligationId")
	}
	out.Root = params["root"]
	if raw, exists := params["snapshot"]; exists && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:snapshot")
		}
		out.Snapshot = encoded
	}
	if value, ok := params["expectedSnapshotPath"].(string); ok {
		out.ExpectedSnapshotPath = value
	}
	space, _ := params["coordinateSpace"].(string)
	if space == "" {
		space = "logical"
	}
	if space != "logical" && space != "physical" && space != "ratio" {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:coordinateSpace")
	}
	out.CoordinateSpace = space
	if raw, exists := params["tolerance"]; exists && raw != nil {
		tolerance, ok := numericFloat(raw)
		if !ok || tolerance < 0 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:tolerance")
		}
		out.Tolerance = tolerance
	}
	if raw, ok := params["compareText"].(bool); ok {
		value := raw
		out.CompareText = &value
	}
	if rawOrder, ok := params["order"].(map[string]any); ok {
		if raw, ok := rawOrder["strictOrder"].(bool); ok {
			out.StrictOrder = raw
		}
		if raw, ok := rawOrder["siblingOrder"].(bool); ok {
			out.SiblingOrder = raw
		}
	}
	if raw, exists := params["maxExtraNodes"]; exists && raw != nil {
		value, ok := contracts.JSONInteger(raw)
		if !ok || value < 0 || value > 10000 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:maxExtraNodes")
		}
		out.MaxExtraNodes = int(value)
	}
	if raw, exists := params["maxMissingNodes"]; exists && raw != nil {
		value, ok := contracts.JSONInteger(raw)
		if !ok || value < 0 || value > 10000 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:maxMissingNodes")
		}
		out.MaxMissingNodes = int(value)
	}
	for _, key := range []string{"ignoreSelectors", "ignoreTextSelectors"} {
		raw, exists := params[key]
		if !exists || raw == nil {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:" + key)
		}
		for _, item := range list {
			if item == nil {
				return out, errors.New("LAYOUT_PARAMETERS_INVALID:" + key)
			}
		}
		if key == "ignoreSelectors" {
			out.IgnoreSelectors = list
		} else {
			out.IgnoreTextSelectors = list
		}
	}
	if raw, exists := params["rules"]; exists && raw != nil {
		list, ok := raw.([]any)
		if !ok || len(list) == 0 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:rules")
		}
		out.Rules = make([]RuleRequest, 0, len(list))
		for index, item := range list {
			object, ok := item.(map[string]any)
			if !ok {
				return out, fmt.Errorf("LAYOUT_PARAMETERS_INVALID:rules[%d]", index)
			}
			rule, err := decodeRule(object)
			if err != nil {
				return out, err
			}
			out.Rules = append(out.Rules, rule)
		}
	}
	hasRules := len(out.Rules) != 0
	hasSnapshot := len(out.Snapshot) != 0 || out.ExpectedSnapshotPath != ""
	if hasRules == hasSnapshot {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:exactly one of rules or snapshot/expectedSnapshotPath is required")
	}
	return out, nil
}

func decodeRule(object map[string]any) (RuleRequest, error) {
	rule := RuleRequest{}
	rule.Type, _ = object["type"].(string)
	rule.ID, _ = object["id"].(string)
	rule.Selector = object["selector"]
	rule.Container = object["container"]
	rule.Other = object["other"]
	rule.Edge, _ = object["edge"].(string)
	switch rule.Type {
	case "inside", "below", "above", "leftOf", "rightOf", "aligned", "noOverlap", "minTouchSize", "visibleCount":
	default:
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.type")
	}
	if rule.Selector == nil {
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.selector")
	}
	if raw, ok := object["others"]; ok && raw != nil {
		list, valid := raw.([]any)
		if !valid {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.others")
		}
		for _, item := range list {
			if item == nil {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.others")
			}
		}
		rule.Others = list
	}
	for _, field := range []struct {
		key    string
		target **float64
	}{
		{"minGap", &rule.MinGap}, {"maxGap", &rule.MaxGap}, {"tolerance", &rule.Tolerance},
		{"minWidth", &rule.MinWidth}, {"minHeight", &rule.MinHeight},
	} {
		if raw, exists := object[field.key]; exists && raw != nil {
			value, ok := numericFloat(raw)
			if !ok || value < 0 {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule." + field.key)
			}
			*field.target = &value
		}
	}
	if rule.MinGap != nil && rule.MaxGap != nil && *rule.MinGap > *rule.MaxGap {
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.minGap>maxGap")
	}
	for _, field := range []struct {
		key    string
		target **int
	}{
		{"min", &rule.Min}, {"max", &rule.Max}, {"exact", &rule.Exact},
	} {
		if raw, exists := object[field.key]; exists && raw != nil {
			value, ok := contracts.JSONInteger(raw)
			if !ok || value < 0 || value > 100000 {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule." + field.key)
			}
			parsed := int(value)
			*field.target = &parsed
		}
	}
	if raw, exists := object["allVisible"]; exists && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.allVisible")
		}
		rule.AllVisible = &value
	}
	if raw, exists := object["padding"]; exists && raw != nil {
		padding, err := paddingFromRaw(raw)
		if err != nil {
			return rule, err
		}
		rule.Padding = padding
	}
	switch rule.Type {
	case "inside":
		if rule.Container == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.container")
		}
	case "below", "above", "leftOf", "rightOf":
		if rule.Other == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.other")
		}
	case "aligned":
		if rule.Other == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.other")
		}
		switch rule.Edge {
		case "left", "right", "top", "bottom", "centerX", "centerY":
		default:
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.edge")
		}
	case "minTouchSize":
		if rule.MinWidth == nil && rule.MinHeight == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.minTouchSize")
		}
	case "visibleCount":
		if rule.Min == nil && rule.Max == nil && rule.Exact == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
		if rule.Exact != nil && (rule.Min != nil || rule.Max != nil) {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
		if rule.Min != nil && rule.Max != nil && *rule.Min > *rule.Max {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
	}
	return rule, nil
}

func paddingFromRaw(raw any) (*Padding, error) {
	if raw == nil {
		return &Padding{}, nil
	}
	switch value := raw.(type) {
	case float64, json.Number, int:
		parsed, ok := numericFloat(value)
		if !ok || parsed < 0 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		return &Padding{Left: parsed, Right: parsed, Top: parsed, Bottom: parsed}, nil
	case []any:
		if len(value) != 4 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		parts := make([]float64, 4)
		for index, item := range value {
			parsed, ok := numericFloat(item)
			if !ok || parsed < 0 {
				return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
			}
			parts[index] = parsed
		}
		return &Padding{Left: parts[0], Right: parts[1], Top: parts[2], Bottom: parts[3]}, nil
	case []float64:
		if len(value) != 4 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		for _, item := range value {
			if item < 0 || !finite(item) {
				return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
			}
		}
		return &Padding{Left: value[0], Right: value[1], Top: value[2], Bottom: value[3]}, nil
	}
	return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
}
