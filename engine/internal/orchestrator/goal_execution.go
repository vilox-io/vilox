package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"strings"
)

func (o *Orchestrator) goalInputs(ctx context.Context, workspace string, a contracts.Attempt, refs []string) ([]contracts.NativeInput, error) {
	inputs := make([]contracts.NativeInput, 0, len(refs))
	for _, ref := range refs {
		var input contracts.NativeInput
		if _, err := o.Store.GetInWorkspace(ctx, "input", ref, workspace, &input); err != nil {
			return inputs, err
		}
		if input.AttemptID != a.AttemptID || input.DeviceID != a.DeviceID {
			return inputs, errors.New("GOAL_INPUT_OWNER_MISMATCH")
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

func (o *Orchestrator) executeGoalStep(ctx context.Context, workspace string, a contracts.Attempt, request contracts.GoalRequest, observation contracts.Observation, step *contracts.GoalTraceStep) ([]contracts.NativeInput, []string, error) {
	if strings.HasPrefix(step.Operation, "web.") {
		return o.executeGoalWeb(ctx, workspace, a, step)
	}
	if step.Operation == "wait" {
		var condition contracts.GoalCondition
		for _, candidate := range request.Until {
			matched, err := authority.NativeCondition(observation, contracts.NativeWaitRequest{Selector: candidate.Selector, Condition: candidate.Condition, Expected: candidate.Expected})
			if err != nil {
				return nil, nil, err
			}
			if !matched {
				condition = candidate
				break
			}
		}
		if condition.Selector == nil {
			return nil, nil, errors.New("GOAL_WAIT_CONDITION_REQUIRED")
		}
		step.Params = map[string]any{"selector": condition.Selector, "condition": condition.Condition, "expected": condition.Expected}
		wait, err := o.Authority.WaitNative(ctx, workspace, a.HoldID, a.AttemptID, contracts.NativeWaitRequest{Selector: condition.Selector, Condition: condition.Condition, Expected: condition.Expected})
		if wait.Observation != nil {
			step.ObservationID = wait.Observation.ObsID
		}
		return nil, wait.EvidenceRefs, err
	}
	if step.Operation == "vision" {
		return o.executeGoalVision(ctx, workspace, a, request, observation, step)
	}
	if step.Operation == "key" {
		input, err := o.Authority.Input(ctx, workspace, a.HoldID, a.AttemptID, store.ID("input"), "key", map[string]any{"app": observation.AppContext, "key": step.Params["key"]}, "")
		if input.InputID == "" {
			return nil, nil, err
		}
		return []contracts.NativeInput{input}, nil, err
	}
	if !step.Portable && step.Operation != "scroll" {
		fresh, params, err := o.refreshGoalTarget(ctx, workspace, a, observation, step.Operation, step.Params)
		if err != nil {
			return nil, nil, err
		}
		step.ObservationID = fresh.ObsID
		delete(params, "inputRef")
		params["app"] = fresh.AppContext
		input, err := o.Authority.Input(ctx, workspace, a.HoldID, a.AttemptID, store.ID("input"), step.Operation, params, fresh.ObsID)
		if input.InputID == "" {
			return nil, nonEmptyRefs(fresh.TreeRef, fresh.ScreenshotRef), err
		}
		return []contracts.NativeInput{input}, nonEmptyRefs(fresh.TreeRef, fresh.ScreenshotRef), err
	}
	replace, _ := step.Params["replace"].(bool)
	action := contracts.NativeActionRequest{OperationID: step.OperationID, Action: step.Operation, Selector: step.Params["selector"], Text: getString(step.Params, "text"), Direction: getString(step.Params, "direction")}
	if step.Operation == "type" {
		action.Replace = &replace
	}
	outcome, err := o.Authority.ActionNative(ctx, workspace, a.HoldID, a.AttemptID, action)
	if outcome.ObservationID != "" {
		step.ObservationID = outcome.ObservationID
	}
	inputs, readErr := o.goalInputs(context.WithoutCancel(ctx), workspace, a, outcome.InputRefs)
	return inputs, outcome.EvidenceRefs, errors.Join(err, readErr)
}

func (o *Orchestrator) executeGoalVision(ctx context.Context, workspace string, a contracts.Attempt, request contracts.GoalRequest, observation contracts.Observation, step *contracts.GoalTraceStep) ([]contracts.NativeInput, []string, error) {
	source := observation
	var err error
	if !contracts.ObservationHasPixels(source.Projection) {
		source, err = o.agentObservation(ctx, workspace, a, contracts.ObservePixels)
		if err != nil {
			return nil, nil, err
		}
	}
	result, source, err := o.groundVisualObservation(ctx, workspace, a, source, request.Goal, "refine", nil)
	if err != nil {
		return nil, nil, err
	}
	target, err := o.saveVisualTarget(ctx, workspace, a, source, result)
	if err != nil {
		return nil, nil, err
	}
	step.Params = map[string]any{"description": request.Goal, "targetId": target.TargetID}
	principal := authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{workspace}}
	params := map[string]any{"operation": "tap"}
	authored := map[string]any{"operation": "agent.act", "params": map[string]any{"operationId": request.OperationID, "step": step.OperationID, "description": request.Goal}}
	input, current, err := o.executeGroundedVisual(ctx, principal, workspace, a, source, target, store.ID("input"), params, authored)
	if current.ObsID != "" {
		step.ObservationID = current.ObsID
	}
	refs := appendUnique(target.EvidenceRefs, nonEmptyRefs(current.TreeRef, current.ScreenshotRef)...)
	if input.InputID == "" {
		return nil, refs, err
	}
	return []contracts.NativeInput{input}, refs, err
}
