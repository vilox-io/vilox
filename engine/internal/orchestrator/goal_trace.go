package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"

	"dev.vilox/engine/internal/contracts"
)

func appendUnique(values []string, extra ...string) []string {
	seen := make(map[string]bool, len(values)+len(extra))
	for _, value := range values {
		seen[value] = true
	}
	for _, value := range extra {
		if value != "" && !seen[value] {
			values = append(values, value)
			seen[value] = true
		}
	}
	return values
}

// Compile only recorded actions and the caller's explicit expectations.
// Observed values never become expectations. A model-dependent trace remains
// a model-dependent act step instead of freezing capture-local coordinates.
func compileGoalFlow(goal contracts.GoalSpec, result contracts.GoalResult) (string, map[string]string, error) {
	if result.Status != "completed" && result.Status != "explored" {
		return "", nil, errors.New("GOAL_TRACE_NOT_COMPLETED")
	}
	values := map[string]string{}
	declarations := map[string]string{}
	for ref, input := range goal.Inputs {
		values[ref] = input.Text
		declarations[ref] = "string"
	}
	steps := []any{}
	modelRequired := false
	for _, step := range result.Steps {
		modelRequired = modelRequired || step.ModelRequired || !step.Portable
	}
	if modelRequired {
		data := map[string]any{}
		for ref, input := range goal.Inputs {
			data[ref] = map[string]any{"valueFrom": ref, "replace": input.Replace}
		}
		act := map[string]any{"goal": goal.Goal, "inputs": data, "allowVision": goal.AllowVision}
		if goal.DecisionSource != "" {
			act["decisionSource"] = goal.DecisionSource
		}
		if goal.Web.URL != "" {
			act["web"] = goal.Web
		}
		if len(goal.Until) > 0 {
			act["until"] = goal.Until
		}
		steps = append(steps, map[string]any{"act": act})
	} else {
		for _, step := range result.Steps {
			params := step.Params
			switch step.Operation {
			case "web.click", "web.fill":
				web := map[string]any{"scope": params["web"], "selector": params["selector"], "action": "click"}
				if step.Operation == "web.fill" {
					web["action"], web["valueFrom"] = "fill", params["inputRef"]
				}
				steps = append(steps, map[string]any{"web": web})
			case "tap":
				steps = append(steps, map[string]any{"tap": params["selector"]})
			case "type":
				steps = append(steps, map[string]any{"type": map[string]any{"selector": params["selector"], "valueFrom": params["inputRef"], "replace": params["replace"]}})
			case "scroll":
				steps = append(steps, map[string]any{"scroll": map[string]any{"selector": params["selector"], "direction": params["direction"]}})
			case "key":
				steps = append(steps, map[string]any{"key": params["key"]})
			case "wait":
				steps = append(steps, map[string]any{"until": params})
			default:
				return "", nil, errors.New("GOAL_TRACE_OPERATION_UNSUPPORTED")
			}
		}
	}
	requires := map[string]any{}
	for index, condition := range goal.Until {
		id := fmt.Sprintf("goal-check-%d", index+1)
		requires[id] = "ui"
		ui := map[string]any{"selector": condition.Selector}
		switch condition.Condition {
		case "visible":
			ui["visible"] = condition.Expected
		case "checked":
			ui["checked"] = condition.Expected
		case "text":
			ui["text"] = map[string]any{"equals": condition.Expected}
		default:
			return "", nil, errors.New("GOAL_CONDITION_UNSUPPORTED")
		}
		steps = append(steps, map[string]any{"check": map[string]any{"id": id, "ui": ui}})
	}
	for index, condition := range goal.Web.Until {
		id := fmt.Sprintf("goal-web-check-%d", index+1)
		requires[id] = "ui"
		steps = append(steps, map[string]any{"check": map[string]any{"id": id, "web": map[string]any{"scope": contracts.GoalWebScope{URL: goal.Web.URL, RootPath: goal.Web.RootPath, DebugPort: goal.Web.DebugPort}, "selector": condition.Selector, "matcher": condition.Matcher, "expected": condition.Expected}}})
	}
	// Actionability belongs to each Locator operation. Moving a later target
	// into setup can prevent the recorded navigation from ever reaching it.
	source, err := json.MarshalIndent(map[string]any{"case": goal.Goal, "requires": requires, "setup": []any{"terminate", "launch"}, "steps": steps, "inputs": declarations, "cleanup": []any{"terminate"}}, "", "  ")
	return string(source), values, err
}

func goalFlowNetwork(source string) (string, error) {
	var flow map[string]any
	if err := json.Unmarshal([]byte(source), &flow); err != nil {
		return "", err
	}
	flow["network"] = map[string]any{"scope": "recorded-network"}
	raw, err := json.MarshalIndent(flow, "", "  ")
	return string(raw), err
}
