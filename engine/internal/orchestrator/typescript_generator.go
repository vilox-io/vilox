package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

type authorPlanStep struct {
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params"`
}
type authorPlan struct {
	Options map[string]any   `json:"options"`
	Setup   []authorPlanStep `json:"setup"`
	Steps   []authorPlanStep `json:"steps"`
	Cleanup []authorPlanStep `json:"cleanup"`
}

// The model supplies data, never executable JavaScript. This compiler emits
// ordinary author API calls once; no plan or interpreter enters the snapshot.
func compileAuthorPlan(title string, value any) (string, error) {
	if err := contracts.Validate("AuthorPlan", value); err != nil {
		return "", fmt.Errorf("AUTHOR_PLAN_INVALID: %w", err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var plan authorPlan
	if contracts.DecodeJSON(raw, &plan) != nil {
		return "", errors.New("AUTHOR_PLAN_INVALID")
	}
	literal := authorLiteral
	var source strings.Builder
	source.WriteString("import { test, expect, op } from '@vilox/test';\n\n")
	emit := func(steps []authorPlanStep) (string, error) {
		var body strings.Builder
		for _, step := range steps {
			statement, err := compileAuthorStep(step)
			if err != nil {
				return "", err
			}
			body.WriteString("  " + statement + "\n")
		}
		return body.String(), nil
	}
	if len(plan.Setup) > 0 {
		body, err := emit(plan.Setup)
		if err != nil {
			return "", err
		}
		source.WriteString("test.beforeEach(async context => {\n" + body + "});\n\n")
	}
	// Independent teardown callbacks let the lifecycle attempt every cleanup even
	// when an earlier cleanup fails. Each remains part of the frozen registration.
	for _, step := range plan.Cleanup {
		body, err := emit([]authorPlanStep{step})
		if err != nil {
			return "", err
		}
		source.WriteString("test.afterEach(async context => {\n" + body + "});\n\n")
	}
	body, err := emit(plan.Steps)
	if err != nil {
		return "", err
	}
	source.WriteString("test(" + literal(title) + ", " + literal(plan.Options) + ", async context => {\n" + body + "});\n")
	return source.String(), nil
}
func compileAuthorStep(step authorPlanStep) (string, error) {
	params := step.Params
	if params["observationId"] != nil {
		return "", errors.New("AUTHOR_PLAN_CAPTURE_ANCHOR_FORBIDDEN")
	}
	for _, name := range []string{"selector", "targetSelector", "rowSelector", "container", "start", "end", "blocker"} {
		if selector, exists := params[name]; exists && hasCaptureNodeID(selector) {
			return "", errors.New("AUTHOR_PLAN_CAPTURE_ANCHOR_FORBIDDEN")
		}
	}
	if step.Operation == "ui.handleInterruption" {
		policy, _ := params["policy"].(map[string]any)
		if hasCaptureNodeID(policy["target"]) {
			return "", errors.New("AUTHOR_PLAN_CAPTURE_ANCHOR_FORBIDDEN")
		}
	}
	if step.Operation == "native.collect" {
		raw, _ := json.Marshal(params["fields"])
		var fields map[string]map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			return "", errors.New("AUTHOR_PLAN_COLLECT_FIELDS_INVALID")
		}
		for _, field := range fields {
			if hasCaptureNodeID(field["selector"]) {
				return "", errors.New("AUTHOR_PLAN_CAPTURE_ANCHOR_FORBIDDEN")
			}
		}
	}
	literal := authorLiteral
	copyExcept := func(keys ...string) map[string]any {
		out := map[string]any{}
		for key, value := range params {
			skip := false
			for _, omit := range keys {
				skip = skip || key == omit
			}
			if !skip {
				out[key] = value
			}
		}
		return out
	}
	locator := func(value any) string { return "context.ui.locator(" + literal(value) + ")" }
	switch step.Operation {
	case "ui.handleInterruption":
		return "await context.ui.handleInterruption(" + literal(params) + ");", nil
	case "launch":
		return "await context.app.launch(" + literal(params) + ");", nil
	case "terminate":
		return "await context.app.terminate(" + literal(params) + ");", nil
	case "background":
		if params["durationMs"] == nil {
			return "await context.app.background();", nil
		}
		return "await context.app.background(" + literal(params["durationMs"]) + ");", nil
	case "key":
		return "await context.ui.key(" + literal(params["key"]) + ");", nil
	case "swipe":
		return "await context.ui.swipe(" + literal(copyExcept("observationId")) + ");", nil
	case "native.action":
		target := locator(params["selector"])
		options := copyExcept("action", "selector", "targetSelector", "text", "checked", "scale", "direction")
		switch params["action"] {
		case "tap":
			return "await " + target + ".click(" + literal(options) + ");", nil
		case "longPress":
			return "await " + target + ".longPress(" + literal(options) + ");", nil
		case "doubleTap":
			return "await " + target + ".doubleTap(" + literal(options) + ");", nil
		case "type":
			if _, ok := params["text"].(string); !ok {
				return "", errors.New("AUTHOR_PLAN_TYPE_TEXT_REQUIRED")
			}
			return "await " + target + ".type(" + literal(params["text"]) + ", " + literal(options) + ");", nil
		case "setChecked":
			checked, ok := params["checked"].(bool)
			if !ok {
				return "", errors.New("AUTHOR_PLAN_CHECKED_REQUIRED")
			}
			method := "uncheck"
			if checked {
				method = "check"
			}
			return "await " + target + "." + method + "(" + literal(options) + ");", nil
		case "drag":
			if params["targetSelector"] == nil {
				return "", errors.New("AUTHOR_PLAN_DRAG_TARGET_REQUIRED")
			}
			return "await " + target + ".dragTo(" + locator(params["targetSelector"]) + ", " + literal(options) + ");", nil
		case "pinch":
			if params["scale"] == nil {
				return "", errors.New("AUTHOR_PLAN_PINCH_SCALE_REQUIRED")
			}
			return "await " + target + ".pinch(" + literal(params["scale"]) + ", " + literal(options) + ");", nil
		case "scroll":
			if params["direction"] == nil {
				return "", errors.New("AUTHOR_PLAN_SCROLL_DIRECTION_REQUIRED")
			}
			return "await " + target + ".scroll(" + literal(params["direction"]) + ", " + literal(options) + ");", nil
		}
	case "native.scroll":
		options := copyExcept("selector", "container")
		// JSON orders keys deterministically before adding the Locator-valued member.
		object := literal(options)
		object = strings.TrimSuffix(object, "}")
		if params["container"] != nil {
			if len(options) > 0 {
				object += ","
			}
			object += `"container":` + locator(params["container"])
		}
		return "await " + locator(params["selector"]) + ".scrollIntoViewIfNeeded(" + object + "});", nil
	case "native.collect":
		options := copyExcept("rowSelector", "container", "start", "end")
		object := strings.TrimSuffix(literal(options), "}")
		for _, name := range []string{"container", "start", "end"} {
			if options == nil || params[name] == nil {
				return "", errors.New("AUTHOR_PLAN_COLLECT_BOUNDARIES_REQUIRED")
			}
			object += "," + literal(name) + ":" + locator(params[name])
		}
		return "await " + locator(params["rowSelector"]) + ".collect(" + object + "});", nil
	case "backend", "wait", "check.ui", "check.network", "check.backend", "check.value", "check.visual":
		return "await op(" + literal(step.Operation) + ", " + literal(params) + ");", nil
	case "net.request":
		request := "context.net.request(" + literal(params["match"]) + ")"
		options := copyExcept("match", "obligationId")
		if obligation, ok := params["obligationId"].(string); ok {
			return "await expect(" + request + ", " + literal(obligation) + ").toHaveBeenCalled(" + literal(options) + ");", nil
		}
		return "await " + request + ".wait(" + literal(options) + ");", nil
	case "agent.act":
		return "await context.agent.act(" + literal(params["goal"]) + ", " + literal(copyExcept("goal")) + ");", nil
	case "web":
		encoded, _ := json.Marshal(params["scope"])
		var scope contracts.GoalWebScope
		if contracts.DecodeJSON(encoded, &scope) != nil {
			return "", errors.New("AUTHOR_PLAN_WEB_SCOPE_INVALID")
		}
		binding := map[string]any{"url": scope.URL}
		if scope.DebugPort != 0 {
			binding["debugPort"] = scope.DebugPort
		}
		page := "(await context.web.page(" + literal(binding) + "))"
		for _, root := range scope.RootPath {
			if root.Kind == "frame" {
				page = "(await " + page + ".frame(" + literal(root.Selector) + ", " + literal(root.ExpectedURL) + "))"
			} else {
				page = "(await " + page + ".shadow(" + literal(root.Selector) + "))"
			}
		}
		action, _ := params["action"].(string)
		if action == "check" {
			if params["matcher"] == nil || params["obligationId"] == nil {
				return "", errors.New("AUTHOR_PLAN_WEB_CHECK_REQUIRED")
			}
			return "await " + page + ".assertion(" + literal(params["selector"]) + ", " + literal(params["obligationId"]) + ", " + literal(params["matcher"]) + ", " + literal(params["expected"]) + ", false);", nil
		}
		if action == "fill" {
			if _, ok := params["text"].(string); !ok {
				return "", errors.New("AUTHOR_PLAN_WEB_TEXT_REQUIRED")
			}
		}
		if action == "fill" {
			return "await " + page + ".mutate(" + literal("web."+action) + ", " + literal(params["selector"]) + ", " + literal(params["text"]) + ");", nil
		}
		return "await " + page + ".mutate(" + literal("web."+action) + ", " + literal(params["selector"]) + ");", nil
	}
	return "", errors.New("AUTHOR_PLAN_OPERATION_UNSUPPORTED")
}

// JSON objects must retain own data properties when compiled into JavaScript.
// Only this one key has different semantics in an ordinary object literal.
func authorLiteral(value any) string {
	raw, err := json.Marshal(value)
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
			for key := range object {
				keys = append(keys, key)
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
	return render(raw)
}

// Capture-local handles cannot become a frozen model-authored locator. Ordinary
// TypeScript authors may still use handles in the lifetime of their own capture.
func hasCaptureNodeID(value any) bool {
	raw, err := json.Marshal(value)
	if err != nil {
		return true
	}
	var node any
	if json.Unmarshal(raw, &node) != nil {
		return true
	}
	var visit func(any) bool
	visit = func(value any) bool {
		switch item := value.(type) {
		case map[string]any:
			if _, exists := item["nodeId"]; exists {
				return true
			}
			for _, child := range item {
				if visit(child) {
					return true
				}
			}
		case []any:
			for _, child := range item {
				if visit(child) {
					return true
				}
			}
		}
		return false
	}
	return visit(node)
}
