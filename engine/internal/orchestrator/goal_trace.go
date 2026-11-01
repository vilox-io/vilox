package orchestrator

import (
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

// Compile only recorded actions and caller-supplied expectations into the same
// TypeScript generator used for model plans. Capture-local coordinates never
// become portable intent, and observations never become expected values.
func compileGoalTypeScript(goal contracts.GoalSpec, result contracts.GoalResult, networkScope string) (string, error) {
	if result.Status != "completed" && result.Status != "explored" {
		return "", errors.New("GOAL_TRACE_NOT_COMPLETED")
	}
	steps := []authorPlanStep{}
	modelRequired := false
	for _, step := range result.Steps {
		modelRequired = modelRequired || step.ModelRequired || !step.Portable
	}
	if modelRequired {
		params := map[string]any{"goal": goal.Goal, "allowVision": goal.AllowVision}
		if goal.Inputs != nil {
			params["inputs"] = goal.Inputs
		}
		if goal.DecisionSource != "" {
			params["decisionSource"] = goal.DecisionSource
		}
		if goal.Web.URL != "" {
			params["web"] = goal.Web
		}
		if len(goal.Until) > 0 {
			params["until"] = goal.Until
		}
		steps = append(steps, authorPlanStep{Operation: "agent.act", Params: params})
	} else {
		for _, step := range result.Steps {
			params := step.Params
			switch step.Operation {
			case "tap":
				steps = append(steps, authorPlanStep{Operation: "native.action", Params: map[string]any{"action": "tap", "selector": params["selector"]}})
			case "type", "web.fill":
				ref, _ := params["inputRef"].(string)
				input, exists := goal.Inputs[ref]
				if !exists {
					return "", errors.New("GOAL_TRACE_INPUT_MISSING")
				}
				if step.Operation == "web.fill" {
					steps = append(steps, authorPlanStep{Operation: "web", Params: map[string]any{"scope": params["web"], "selector": params["selector"], "action": "fill", "text": input.Text}})
				} else {
					replace := input.Replace
					if value, ok := params["replace"].(bool); ok {
						replace = value
					}
					steps = append(steps, authorPlanStep{Operation: "native.action", Params: map[string]any{"action": "type", "selector": params["selector"], "text": input.Text, "replace": replace}})
				}
			case "web.click":
				steps = append(steps, authorPlanStep{Operation: "web", Params: map[string]any{"scope": params["web"], "selector": params["selector"], "action": "click"}})
			case "scroll":
				steps = append(steps, authorPlanStep{Operation: "native.action", Params: map[string]any{"action": "scroll", "selector": params["selector"], "direction": params["direction"]}})
			case "key":
				steps = append(steps, authorPlanStep{Operation: "key", Params: map[string]any{"key": params["key"]}})
			case "wait":
				steps = append(steps, authorPlanStep{Operation: "wait", Params: params})
			default:
				return "", errors.New("GOAL_TRACE_OPERATION_UNSUPPORTED")
			}
		}
	}
	requires := map[string]any{}
	for index, condition := range goal.Until {
		id := fmt.Sprintf("goal-check-%d", index+1)
		requires[id] = "ui"
		steps = append(steps, authorPlanStep{Operation: "check.ui", Params: map[string]any{"obligationId": id, "selector": condition.Selector, "matcher": condition.Condition, "expected": condition.Expected, "timeoutMs": 10000}})
	}
	for index, condition := range goal.Web.Until {
		id := fmt.Sprintf("goal-web-check-%d", index+1)
		requires[id] = "ui"
		steps = append(steps, authorPlanStep{Operation: "web", Params: map[string]any{"scope": contracts.GoalWebScope{URL: goal.Web.URL, RootPath: goal.Web.RootPath, DebugPort: goal.Web.DebugPort}, "selector": condition.Selector, "action": "check", "matcher": condition.Matcher, "expected": condition.Expected, "obligationId": id}})
	}
	options := map[string]any{"requires": requires}
	if networkScope != "" {
		options["network"] = map[string]any{"scope": networkScope}
	}
	plan := authorPlan{Options: options, Setup: []authorPlanStep{{Operation: "terminate", Params: map[string]any{}}, {Operation: "launch", Params: map[string]any{}}}, Steps: steps, Cleanup: []authorPlanStep{{Operation: "terminate", Params: map[string]any{}}}}
	return compileAuthorPlan(goal.Goal, plan)
}
