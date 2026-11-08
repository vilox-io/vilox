package recording

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

// Preserve JSON own properties when rendering an actual JavaScript literal.
// In particular, __proto__ must not invoke object-literal prototype semantics.
func literal(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var render func(json.RawMessage) string
	render = func(raw json.RawMessage) string {
		if len(raw) > 0 && raw[0] == '{' {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil {
				panic(err)
			}
			keys := make([]string, 0, len(object))
			for k := range object {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			fields := make([]string, 0, len(keys))
			for _, key := range keys {
				encoded, _ := json.Marshal(key)
				name := string(encoded)
				if key == "__proto__" {
					name = "[" + name + "]"
				}
				fields = append(fields, name+":"+render(object[key]))
			}
			return "{" + strings.Join(fields, ",") + "}"
		}
		if len(raw) > 0 && raw[0] == '[' {
			var array []json.RawMessage
			if err := json.Unmarshal(raw, &array); err != nil {
				panic(err)
			}
			items := make([]string, len(array))
			for i, item := range array {
				items[i] = render(item)
			}
			return "[" + strings.Join(items, ",") + "]"
		}
		return string(raw)
	}
	return render(data)
}

func Source(title string, steps []contracts.RecordedStep) string {
	var lines []string
	assertion := false
	requires := map[string]string{}
	for _, step := range steps {
		p := step.Params
		locator := "context.ui.locator(" + literal(p["selector"]) + ")"
		switch step.Operation {
		case "tap":
			lines = append(lines, "await "+locator+".click("+literal(map[string]any{"app": p["app"]})+");")
		case "type":
			lines = append(lines, "await "+locator+".type("+literal(p["text"])+", "+literal(map[string]any{"replace": p["replace"], "app": p["app"]})+");")
		case "key":
			lines = append(lines, "await context.ui.key("+literal(p["key"])+");")
		case "swipe":
			lines = append(lines, "await context.ui.swipe("+literal(p)+");")
		case "launch", "terminate":
			options := make(map[string]any, len(p))
			for key, value := range p {
				if key == "app" {
					options["expectedApp"] = value
				} else {
					options[key] = value
				}
			}
			lines = append(lines, "await context.app."+step.Operation+"("+literal(options)+");")
		case "app.sdk.call":
			lines = append(lines, "await context.app.sdk.call("+literal(p)+");")
		case "assert":
			assertion = true
			requires[step.OperationID] = "ui"
			method := ".toBeVisible()"
			switch p["condition"] {
			case "text":
				method = ".toHaveText(" + literal(p["expected"]) + ")"
			case "checked":
				method = ".toBeChecked()"
				if p["expected"] == false {
					method = ".not.toBeChecked()"
				}
			}
			lines = append(lines, "await expect("+locator+", "+literal(step.OperationID)+")"+method+";")
		}
	}
	imported := "test"
	if assertion {
		imported += ", expect"
	}
	body := ""
	for _, line := range lines {
		body += "  " + line + "\n"
	}
	return "import { " + imported + " } from '@vilox/test';\n\ntest(" + literal(title) + ", { requires: " + literal(requires) + " }, async context => {\n" + body + "});\n"
}

func normalize(operation string, params map[string]any, observation contracts.Observation) (map[string]any, error) {
	copy := map[string]any{}
	for k, v := range params {
		copy[k] = v
	}
	switch operation {
	case "tap", "type", "assert":
		if observation.TreeComplete == nil || !*observation.TreeComplete {
			return nil, errors.New("RECORDING_TREE_INCOMPLETE")
		}
		requested := copy["selector"]
		if requested == nil {
			x, xok := number(copy["x"])
			y, yok := number(copy["y"])
			if !xok || !yok {
				return nil, errors.New("RECORDING_TARGET_REQUIRED")
			}
			var matches []contracts.UINode
			var visit func([]contracts.UINode)
			visit = func(nodes []contracts.UINode) {
				for _, n := range nodes {
					if n.Clickable && n.Enabled && n.Visible != nil && *n.Visible && len(n.Bounds) == 4 && x >= float64(n.Bounds[0]) && x < float64(n.Bounds[2]) && y >= float64(n.Bounds[1]) && y < float64(n.Bounds[3]) {
						matches = append(matches, n)
					}
					visit(n.Children)
				}
			}
			visit(observation.Tree)
			// Flat or overlapping controls cannot be turned into a recorded guess.
			if len(matches) != 1 {
				return nil, errors.New("RECORDING_TARGET_AMBIGUOUS")
			}
			requested = map[string]any{"nodeId": matches[0].NodeID}
		}
		resolved, err := uiselect.Resolve(observation, requested)
		if err != nil {
			return nil, err
		}
		if !resolved.Complete || len(resolved.Nodes) != 1 {
			return nil, errors.New("RECORDING_TARGET_NOT_UNIQUE")
		}
		node := resolved.Nodes[0]
		candidates := []map[string]any{}
		// Keep the author's complete portable intent, including role/label and
		// structural scopes. Capture-local node IDs are the only selectors
		// that need replacement with identity derived from this observation.
		if authored, ok := requested.(map[string]any); ok && uiselect.ValidatePortable(authored) == nil {
			candidates = append(candidates, authored)
		}
		if node.ID != "" {
			candidates = append(candidates, map[string]any{"id": node.ID})
		}
		if node.Text != "" && node.InputProtection != "protected" {
			candidates = append(candidates, map[string]any{"text": node.Text})
			if node.ID != "" {
				candidates = append(candidates, map[string]any{"id": node.ID, "text": node.Text})
			}
		}
		if node.Label != nil && *node.Label != "" {
			candidate := map[string]any{"label": *node.Label}
			if node.Role != nil && *node.Role != "" {
				candidate["role"] = *node.Role
			}
			candidates = append(candidates, candidate)
		}
		if node.Placeholder != nil && *node.Placeholder != "" {
			candidates = append(candidates, map[string]any{"placeholder": *node.Placeholder})
		}
		var portable map[string]any
		for _, candidate := range candidates {
			r, e := uiselect.Resolve(observation, candidate)
			if e == nil && r.Complete && len(r.Nodes) == 1 && r.Nodes[0].NodeID == node.NodeID {
				portable = candidate
				break
			}
		}
		if portable == nil {
			return nil, errors.New("RECORDING_PORTABLE_SELECTOR_REQUIRED")
		}
		copy["selector"] = portable
		if operation != "assert" {
			if explicit, ok := copy["app"]; ok && explicit != observation.AppContext {
				return nil, errors.New("RECORDING_APP_MISMATCH")
			}
			copy["app"] = observation.AppContext
		}
		delete(copy, "x")
		delete(copy, "y")
		if operation == "type" {
			if _, ok := copy["text"].(string); !ok {
				return nil, errors.New("RECORDING_TEXT_REQUIRED")
			}
			if copy["replace"] == nil {
				copy["replace"] = false
			}
			if _, ok := copy["replace"].(bool); !ok {
				return nil, errors.New("RECORDING_REPLACE_INVALID")
			}
		}
		if operation == "assert" {
			condition, _ := copy["condition"].(string)
			switch condition {
			case "visible":
				delete(copy, "expected")
			case "text":
				if node.InputProtection == "protected" {
					return nil, errors.New("RECORDING_PROTECTED_ASSERTION")
				}
				if _, ok := copy["expected"].(string); !ok {
					return nil, errors.New("RECORDING_EXPECTED_REQUIRED")
				}
			case "checked":
				if _, ok := copy["expected"].(bool); !ok {
					return nil, errors.New("RECORDING_EXPECTED_REQUIRED")
				}
			default:
				return nil, errors.New("RECORDING_ASSERTION_INVALID")
			}
		}
	case "key":
		key, _ := copy["key"].(string)
		if !map[string]bool{"Enter": true, "Backspace": true, "Escape": true, "Back": true, "Home": true}[key] {
			return nil, errors.New("RECORDING_KEY_UNSUPPORTED")
		}
	case "swipe":
		if value, exists := copy["durationMs"]; exists {
			duration, ok := contracts.JSONInteger(value)
			if !ok || duration < 10 || duration > 10000 {
				return nil, errors.New("RECORDING_SWIPE_DURATION_INVALID")
			}
		}
		for _, name := range []string{"from", "to"} {
			raw, err := json.Marshal(copy[name])
			var point []float64
			if err != nil || json.Unmarshal(raw, &point) != nil || len(point) != 2 {
				return nil, errors.New("RECORDING_SWIPE_INVALID")
			}
			for _, v := range point {
				if v < 0 || v > 8191 {
					return nil, errors.New("RECORDING_SWIPE_INVALID")
				}
			}
		}
	case "launch", "terminate":
	case "app.sdk.call":
		// The operation reservation supplies inputId; source generation gets
		// only the authored request and creates a fresh ID during replay.
		if _, exists := copy["inputId"]; exists {
			return nil, errors.New("RECORDING_PARAMETER_UNSUPPORTED")
		}
		wire := map[string]any{"inputId": "recording-operation"}
		for key, value := range copy {
			wire[key] = value
		}
		if err := contracts.Validate("AppSDKCallParams", wire); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("RECORDING_OPERATION_UNSUPPORTED: %s", operation)
	}
	allowed := map[string][]string{"tap": {"selector", "app"}, "type": {"selector", "text", "replace", "app"}, "assert": {"selector", "condition", "expected"}, "key": {"key"}, "swipe": {"from", "to", "durationMs"}, "launch": {"app", "abilityName", "arguments"}, "terminate": {"app"}, "app.sdk.call": {"pluginId", "pluginVersion", "bridgeId", "tool", "params", "app", "expectedSDKDeviceId"}}
	for key := range copy {
		found := false
		for _, valid := range allowed[operation] {
			if key == valid {
				found = true
				break
			}
		}
		if !found {
			return nil, errors.New("RECORDING_PARAMETER_UNSUPPORTED")
		}
	}
	return copy, nil
}

func number(value any) (float64, bool) {
	raw, e := json.Marshal(value)
	var result float64
	if e != nil || string(raw) == "null" || json.Unmarshal(raw, &result) != nil {
		return 0, false
	}
	return result, true
}
