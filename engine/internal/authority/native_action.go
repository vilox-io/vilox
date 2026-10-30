package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

func actionRequestValue(request contracts.NativeActionRequest) (map[string]any, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err = json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	// Empty text is an intentional clear, not an omitted author argument.
	if request.Action == "type" {
		value["text"] = request.Text
	}
	return value, nil
}
func (s *nativeScope) actionTargets(observation contracts.Observation, queries []any, policy nativeReadiness, request contracts.NativeActionRequest) ([]contracts.UINode, string, bool, error) {
	layout, err := uiselect.Layout(observation)
	if err != nil {
		return nil, "", false, err
	}
	nodes := []contracts.UINode{}
	states := []any{}
	ready := true
	for _, query := range queries {
		matches, err := uiselect.CompleteResolve(observation, query)
		if err != nil {
			return nil, "", false, err
		}
		if len(matches) > 1 {
			return nil, "", false, errors.New("LOCATOR_AMBIGUOUS")
		}
		if len(matches) == 0 {
			ready = false
			continue
		}
		node := matches[0]
		if node.Visible == nil || containsString(node.UnavailableFields, "visible") {
			return nil, "", false, errors.New("VISIBLE_STATE_UNAVAILABLE")
		}
		if len(node.Bounds) != 4 || node.Bounds[2] < node.Bounds[0] || node.Bounds[3] < node.Bounds[1] {
			return nil, "", false, errors.New("ACTIONABILITY_TARGET_INVALID")
		}
		_, visible := layout.Clip(node)
		if !visible || !node.Enabled {
			ready = false
		}
		// XCTest clickability records a native hit point. Android's similarly
		// named field is a click-listener property and cannot gate input. The
		// cheap iOS probe omits hit points; only a retained input frame must
		// supply one. A satisfied checked state needs no physical interaction.
		needsHitPoint := request.Action == "tap" || request.Action == "type" || request.Action == "pinch" ||
			request.Action == "setChecked" && node.Checked != nil && *node.Checked != *request.Checked
		if s.device.Platform == "ios" && needsHitPoint && observation.ObsID != "" {
			if containsString(node.UnavailableFields, "clickable") {
				return nil, "", false, errors.New("CLICKABLE_STATE_UNAVAILABLE")
			}
			if !node.Clickable {
				ready = false
			}
		}
		nodes = append(nodes, node)
		states = append(states, policy.signatureNode(node))
	}
	if !ready {
		return nodes, "", false, nil
	}
	raw, err := json.Marshal(states)
	return nodes, string(raw), true, err
}
func (a *Authority) ActionNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeActionRequest) (contracts.NativeOperationOutcome, error) {
	value, err := actionRequestValue(request)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	if err = contracts.Validate("NativeActionRequest", value); err != nil {
		return contracts.NativeOperationOutcome{}, errors.New("NATIVE_ACTION_REQUEST_INVALID")
	}
	if err = uiselect.ValidatePortable(request.Selector); err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	queries := []any{request.Selector}
	if request.Action == "drag" {
		if err = uiselect.ValidatePortable(request.TargetSelector); err != nil {
			return contracts.NativeOperationOutcome{}, err
		}
		queries = append(queries, request.TargetSelector)
	}
	if request.Action == "pinch" && request.DurationMs > 2000 {
		return contracts.NativeOperationOutcome{}, errors.New("PINCH_DURATION_INVALID")
	}
	bounded, cancel, err := nativeBudget(ctx, request.TimeoutMs, 30000)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	defer cancel()
	operation, prior, err := a.beginNativeOperation(bounded, workspace, hold, attempt, "action", request.OperationID, value)
	if operation == nil || err != nil {
		return prior, err
	}
	var targets []contracts.UINode
	attributes := []string{}
	if request.Action == "setChecked" {
		attributes = append(attributes, "checked")
	}
	policy, err := operation.scope.readiness(queries, attributes...)
	if err != nil {
		return operation.finish(ctx, "failed", err)
	}
	// Selector-bound tap/type/setChecked commands carry this retained target to
	// the executor, which independently rechecks its identity and guarded facts
	// before effect. Swipes, drags and pinches keep two stable host frames.
	stableGeometry := request.Action == "drag" || request.Action == "scroll" || request.Action == "pinch"
	for {
		observation, err := operation.scope.waitCapture(bounded, stableGeometry, policy, func(obs contracts.Observation) (string, bool, error) {
			var signature string
			var ready bool
			targets, signature, ready, err = operation.scope.actionTargets(obs, queries, policy, request)
			return signature, ready, err
		})
		if err != nil {
			return operation.finish(ctx, "failed", err)
		}
		if err = bounded.Err(); err != nil {
			return operation.finish(ctx, "failed", err)
		}
		params := map[string]any{"selector": request.Selector}
		native := request.Action
		switch request.Action {
		case "scroll":
			if targets[0].Scrollable == nil || !*targets[0].Scrollable || containsString(targets[0].UnavailableFields, "scrollable") {
				return operation.finish(ctx, "failed", errors.New("SCROLL_CONTAINER_REQUIRED"))
			}
			layout, err := uiselect.Layout(observation)
			if err != nil {
				return operation.finish(ctx, "failed", err)
			}
			box, visible := layout.Clip(targets[0])
			if !visible {
				return operation.finish(ctx, "failed", errors.New("LOCATOR_CAPTURE_GEOMETRY_REQUIRED"))
			}
			params, native = swipePoints(box, request.Direction), "swipe"
			if request.DurationMs != 0 {
				params["durationMs"] = request.DurationMs
			}
		case "type":
			params["text"] = request.Text
			replace := false
			if request.Replace != nil {
				replace = *request.Replace
			}
			params["replace"] = replace
		case "setChecked":
			if targets[0].Checked == nil || containsString(targets[0].UnavailableFields, "checked") {
				return operation.finish(ctx, "failed", errors.New("CHECKED_STATE_UNAVAILABLE"))
			}
			if *targets[0].Checked == *request.Checked {
				return operation.finish(ctx, "noop", nil)
			}
			native = "tap"
			// The desired state must not be toggled away if it changes between
			// the read and dispatch. Carry that logical precondition as part of
			// the selector, independently of the physical tap requirements.
			params["selector"] = map[string]any{"kind": "and", "locators": []any{request.Selector, map[string]any{"checked": *targets[0].Checked}}}
		case "drag":
			layout, layoutErr := uiselect.Layout(observation)
			if layoutErr != nil {
				return operation.finish(ctx, "failed", layoutErr)
			}
			centers := [][]int64{}
			for _, target := range targets {
				box, visible := layout.Clip(target)
				if !visible {
					return operation.finish(ctx, "failed", errors.New("LOCATOR_CAPTURE_GEOMETRY_REQUIRED"))
				}
				centers = append(centers, []int64{(box[0] + box[2]) / 2, (box[1] + box[3]) / 2})
			}
			params = map[string]any{"from": centers[0], "to": centers[1]}
			duration := request.DurationMs
			if duration == 0 {
				duration = 800
			}
			params["durationMs"] = duration
		case "pinch":
			duration := request.DurationMs
			if duration == 0 {
				duration = 800
			}
			params["scale"], params["durationMs"] = request.Scale, duration
		}
		if err = operation.input(bounded, native, params, observation); err != nil {
			if errors.Is(err, errNativeTargetChanged) {
				continue
			}
			return operation.finish(ctx, "failed", err)
		}
		if request.Action == "setChecked" {
			_, err = operation.scope.waitCapture(bounded, false, policy, func(obs contracts.Observation) (string, bool, error) {
				matched, err := NativeCondition(obs, contracts.NativeWaitRequest{Selector: request.Selector, Condition: "checked", Expected: *request.Checked})
				return "checked", matched, err
			})
			if err != nil {
				return operation.finish(ctx, "failed", err)
			}
		}
		return operation.finish(ctx, "succeeded", nil)
	}
}
