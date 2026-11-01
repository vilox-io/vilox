package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

func nativeRequestValue(request any, verify contracts.NativeActVerify) (map[string]any, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err = contracts.DecodeJSON(raw, &value); err != nil {
		return nil, err
	}
	if verify.Kind == "valueEquals" {
		value["verify"].(map[string]any)["value"] = verify.Value
	}
	return value, nil
}
func actionRequestValue(request contracts.NativeActionRequest) (map[string]any, error) {
	value, err := nativeRequestValue(request, request.Verify)
	if err != nil {
		return nil, err
	}
	// Empty text is an intentional clear, not an omitted author argument.
	if request.Action == "type" {
		value["text"] = request.Text
	}
	return value, nil
}

func nativeActionParams(request contracts.NativeActionRequest, value map[string]any) map[string]any {
	action := map[string]any{"kind": request.Action}
	target := request.Selector
	switch request.Action {
	case "longPress":
		duration := request.DurationMs
		if duration == 0 {
			duration = 1500
		}
		action["durationMs"] = duration
	case "type":
		action["text"], action["mode"] = request.Text, "append"
		if request.Replace != nil && *request.Replace {
			action["mode"] = "replace"
		}
	case "setChecked":
		action["checked"] = *request.Checked
	case "drag":
		duration := request.DurationMs
		if duration == 0 {
			duration = 800
		}
		action["durationMs"], action["to"] = duration, map[string]any{"selector": request.TargetSelector}
	case "pinch":
		duration := request.DurationMs
		if duration == 0 {
			duration = 800
		}
		action["durationMs"], action["scale"] = duration, request.Scale
	case "scroll":
		action["kind"], action["direction"] = "swipe", request.Direction
		if request.DurationMs != 0 {
			action["durationMs"] = request.DurationMs
		}
		target = map[string]any{"kind": "and", "locators": []any{request.Selector, map[string]any{"scrollable": true}}}
	}
	timeout := request.TimeoutMs
	if timeout == 0 {
		timeout = 30000
	}
	params := map[string]any{"app": request.App, "target": map[string]any{"selector": target}, "action": action, "timeoutMs": timeout}
	if verify, ok := value["verify"]; ok {
		params["verify"] = verify
	}
	if request.Capture != "" {
		params["capture"] = request.Capture
	}
	return params
}

// The author action is one durable child and one device Act. Selector
// resolution, actionability and verification belong to that device lifecycle.
func (a *Authority) ActionNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeActionRequest) (contracts.NativeOperationOutcome, error) {
	value, err := actionRequestValue(request)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	if contracts.Validate("NativeActionRequest", value) != nil {
		return contracts.NativeOperationOutcome{}, errors.New("NATIVE_ACTION_REQUEST_INVALID")
	}
	for _, selector := range []any{request.Selector, request.TargetSelector, request.Verify.Selector} {
		if selector != nil {
			if err := uiselect.ValidatePortable(selector); err != nil {
				return contracts.NativeOperationOutcome{}, err
			}
		}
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
	params := nativeActionParams(request, value)
	if request.App == "" {
		provider := a.providers[operation.scope.device.Platform]
		app, err := provider.AppContext(bounded, operation.scope.device)
		if err != nil {
			return operation.finish(ctx, "failed", err)
		}
		params["app"] = app
	}
	return operation.finishAct(bounded, params)
}
