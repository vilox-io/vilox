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
	plan, err := recordedGoalPlan(goal, result)
	if err != nil {
		return "", err
	}
	if networkScope != "" {
		plan.Options["network"] = map[string]any{"scope": networkScope}
	}
	return compileRecordedGoalPlan(goal.Goal, plan)
}

func compileRecordedGoalPlan(title string, plan authorPlan) (string, error) {
	source, err := compileAuthorPlan(title, plan)
	if err != nil {
		return "", err
	}
	// The goal starts from the caller's current App state. An observed starting
	// page is not evidence that terminating and relaunching recreates that state.
	// Missing lifecycle hooks also prevent zero-model qualification until a
	// reviewed baseline and cleanup have actually been supplied and exercised.
	if len(plan.Setup) > 0 && len(plan.Cleanup) > 0 {
		return source, nil
	}
	missing := "Setup and cleanup were not recorded"
	if len(plan.Setup) > 0 {
		missing = "Cleanup was not recorded"
	}
	if len(plan.Cleanup) > 0 {
		missing = "Setup was not recorded"
	}
	return "// Preconditions: start from the same App and business state as the source exploration.\n" +
		"// " + missing + "; define and execute missing hooks before zero-model qualification.\n" + source, nil
}

func recordedGoalPlan(goal contracts.GoalSpec, result contracts.GoalResult) (authorPlan, error) {
	if result.Status != "completed" && result.Status != "explored" {
		return authorPlan{}, errors.New("GOAL_TRACE_NOT_COMPLETED")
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
					return authorPlan{}, errors.New("GOAL_TRACE_INPUT_MISSING")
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
				return authorPlan{}, errors.New("GOAL_TRACE_OPERATION_UNSUPPORTED")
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
	return authorPlan{Options: options, Setup: []authorPlanStep{}, Steps: steps, Cleanup: []authorPlanStep{}}, nil
}
