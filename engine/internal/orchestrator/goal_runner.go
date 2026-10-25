package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
	"errors"
	"sort"
)

func goalConditions(observation contracts.Observation, conditions []contracts.GoalCondition) (bool, error) {
	if len(conditions) == 0 {
		return false, nil
	}
	all := true
	for _, condition := range conditions {
		matched, err := authority.NativeCondition(observation, contracts.NativeWaitRequest{Selector: condition.Selector, Condition: condition.Condition, Expected: condition.Expected})
		if err != nil {
			return false, err
		}
		all = all && matched
	}
	return all, nil
}

func (o *Orchestrator) runGoal(ctx context.Context, workspace string, a contracts.Attempt, request contracts.GoalRequest) (result contracts.GoalResult, failure error) {
	result = contracts.GoalResult{OperationID: request.OperationID, Status: "unavailable", Stage: "preparation", Steps: []contracts.GoalTraceStep{}, Inputs: []contracts.NativeInput{}, EvidenceRefs: []string{}}
	if err := contracts.Validate("GoalRequest", request); err != nil {
		return result, err
	}
	for _, condition := range request.Until {
		if err := uiselect.ValidatePortable(condition.Selector); err != nil {
			return result, err
		}
	}
	public, leave, err := o.enterAgentAction(ctx, a.AttemptID)
	if err != nil {
		return result, err
	}
	defer leave()
	id, revision, cached, err := o.beginGoal(ctx, workspace, a, request)
	if cached != nil {
		return *cached, err
	}
	if err != nil {
		return result, err
	}
	defer func() {
		if failure != nil && result.Code == "" {
			result.Code = failure.Error()
		}
		if ctx.Err() != nil {
			result.Status = "cancelled"
			result.Code = "CANCELLED"
			failure = ctx.Err()
		}
		if err := contracts.Validate("GoalResult", result); err != nil {
			failure = errors.Join(failure, err)
			return
		}
		// Final facts survive caller cancellation; native inputs still retain
		// their original settlement and are never fabricated by this artifact.
		if err := o.recordGoal(context.WithoutCancel(ctx), workspace, id, &revision, a, request, result, true); err != nil {
			failure = errors.Join(failure, err)
		}
	}()
	progress := goalProgress{}
	webState := goalWebState{}
	projection := contracts.ObserveTree
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		run, err := o.Status(ctx, workspace, a.RunID)
		if err != nil {
			return result, err
		}
		if run.CancelRequested || contains(run.CancelledDeviceIDs, a.DeviceID) {
			result.Status = "cancelled"
			return result, errors.New("CANCELLED")
		}
		result.Stage = "observation"
		observation, err := o.agentObservation(ctx, workspace, a, projection)
		if err != nil {
			if authority.ObservationFailureCode(err) == "OBSERVATION_CONNECTION_INTERRUPTED" {
				result.Status = "interrupted"
			}
			return result, err
		}
		result.EvidenceRefs = appendUnique(result.EvidenceRefs, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)...)
		result.Stage = "completion"
		complete, err := goalConditions(observation, request.Until)
		if err != nil {
			return result, err
		}
		if request.Web.URL != "" {
			webComplete, refs, err := o.observeGoalWeb(ctx, workspace, a, request, observation, &webState)
			result.EvidenceRefs = appendUnique(result.EvidenceRefs, refs...)
			if err != nil {
				return result, err
			}
			if len(request.Until) == 0 {
				complete = webComplete
			} else if len(request.Web.Until) > 0 {
				complete = complete && webComplete
			}
		}
		if complete {
			result.Status = "completed"
			result.Stage = "finished"
			return result, nil
		}
		device, err := o.Authority.Device(ctx, a.DeviceID)
		if err != nil {
			return result, err
		}
		var keys []string
		if device.Capabilities["key"].Status == "available" {
			keys = device.Capabilities["key"].SupportedKeys
		}
		candidates, err := goalCandidates(observation, request, keys)
		if err != nil {
			return result, err
		}
		if request.Web.URL != "" {
			candidates = append(goalWebCandidates(webState.view, request), candidates...)
		}
		if request.Web.URL == "" && projection == contracts.ObserveTree && request.AllowVision && len(request.Until) == 0 && !goalHasNativeTargets(candidates) {
			// A successful semantic capture with no actionable targets is a
			// canvas path, not a connection/scope failure. Subsequent decisions
			// see actual pixels and stop paying for unused hierarchy captures.
			projection = contracts.ObservePixels
			observation, err = o.agentObservation(ctx, workspace, a, projection)
			if err != nil {
				if authority.ObservationFailureCode(err) == "OBSERVATION_CONNECTION_INTERRUPTED" {
					result.Status = "interrupted"
				}
				return result, err
			}
			result.EvidenceRefs = appendUnique(result.EvidenceRefs, observation.ScreenshotRef)
			candidates, err = goalCandidates(observation, request, keys)
			if err != nil {
				return result, err
			}
		}
		choices := make([]model.Choice, len(candidates))
		for index, candidate := range candidates {
			choices[index] = model.Choice{Value: candidate.ID, Description: candidate.Description}
		}
		result.Stage = "decision"
		selected, err := o.goalChoice(ctx, workspace, a, observation, request, public.history, "next", choices)
		if err != nil {
			return result, err
		}
		var candidate *goalCandidate
		for index := range candidates {
			if candidates[index].ID == selected {
				candidate = &candidates[index]
				break
			}
		}
		if candidate == nil {
			return result, errors.New("GOAL_CANDIDATE_INVALID")
		}
		switch candidate.Operation {
		case "finish":
			if len(request.Until) > 0 || len(request.Web.Until) > 0 {
				result.Status = "condition_not_met"
				result.Stage = "completion"
				return result, errors.New("GOAL_CONDITION_NOT_MET")
			}
			result.Status = "explored"
			result.Stage = "finished"
			return result, nil
		case "none":
			return result, errors.New("GOAL_NO_APPLICABLE_ACTION")
		}
		step := contracts.GoalTraceStep{OperationID: store.ID("goal_step"), Operation: candidate.Operation, Params: map[string]any{}, ObservationID: observation.ObsID,
			InputRefs: []string{}, EvidenceRefs: nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef), Portable: candidate.Portable, ModelRequired: !candidate.Portable}
		if candidate.Operation == "key" {
			step.Params["key"] = candidate.Key
		}
		if candidate.Selector != nil {
			step.Params["selector"] = candidate.Selector
		}
		if candidate.WebContext != "" {
			step.Params["selector"], step.Params["contextId"] = candidate.WebSelector, candidate.WebContext
			step.Params["web"] = contracts.GoalWebScope{URL: request.Web.URL, RootPath: request.Web.RootPath, DebugPort: request.Web.DebugPort}
		}
		if candidate.Operation == "type" || candidate.Operation == "web.fill" {
			refs := make([]string, 0, len(request.Inputs))
			for ref := range request.Inputs {
				if candidate.Operation == "web.fill" && !request.Inputs[ref].Replace {
					continue
				}
				refs = append(refs, ref)
			}
			sort.Strings(refs)
			options := make([]model.Choice, len(refs))
			for index, ref := range refs {
				options[index] = model.Choice{Value: ref, Description: "Exact supplied input " + ref}
			}
			ref, err := o.goalChoice(ctx, workspace, a, observation, request, public.history, "input", options)
			if err != nil {
				return result, err
			}
			value, exists := request.Inputs[ref]
			if !exists {
				return result, errors.New("GOAL_INPUT_REFERENCE_INVALID")
			}
			step.Params["inputRef"], step.Params["text"], step.Params["replace"] = ref, value.Text, value.Replace
		}
		if candidate.Operation == "scroll" {
			direction, err := o.goalChoice(ctx, workspace, a, observation, request, public.history, "direction", []model.Choice{{Value: "up", Description: "Reveal content below"}, {Value: "down", Description: "Reveal content above"}, {Value: "left", Description: "Reveal content to the right"}, {Value: "right", Description: "Reveal content to the left"}})
			if err != nil {
				return result, err
			}
			step.Params["direction"] = direction
		}
		var progressErr error
		if request.Web.URL != "" && step.Operation != "vision" {
			progressErr = progress.advanceWeb(webState.view, step)
		} else {
			progressErr = progress.advance(observation, step.Operation, step.Params)
		}
		if err := progressErr; err != nil {
			if err.Error() == "GOAL_NO_PROGRESS" {
				result.Status = "no_progress"
			}
			return result, err
		}
		result.Stage = "execution"
		inputs, refs, err := o.executeGoalStep(ctx, workspace, a, request, observation, &step)
		if err == nil {
			for _, input := range inputs {
				if input.Settlement != "settled_ok" {
					err = errors.New("NATIVE_INPUT_FAILED")
					break
				}
			}
		}
		step.EvidenceRefs = appendUnique(step.EvidenceRefs, refs...)
		for _, input := range inputs {
			step.InputRefs = append(step.InputRefs, input.InputID)
			public.history.Native(input, "goal action", step.EvidenceRefs...)
		}
		if candidate.Operation == "wait" && err == nil {
			public.history.Wait("explicit completion condition", step.EvidenceRefs...)
		}
		result.Steps = append(result.Steps, step)
		result.Inputs = append(result.Inputs, inputs...)
		result.EvidenceRefs = appendUnique(result.EvidenceRefs, step.EvidenceRefs...)
		if saveErr := o.recordGoal(context.WithoutCancel(ctx), workspace, id, &revision, a, request, result, false); saveErr != nil {
			return result, errors.Join(err, saveErr)
		}
		if err != nil {
			result.Status = "failed"
			for _, input := range inputs {
				if input.Settlement == "interrupted" || input.Settlement == "running" {
					result.Status = "interrupted"
				}
			}
			return result, err
		}
	}
}
