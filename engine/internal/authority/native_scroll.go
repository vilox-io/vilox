package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

func (a *Authority) ScrollNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeScrollRequest) (contracts.NativeOperationOutcome, error) {
	value, err := nativeRequestValue(request, request.Verify)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	if err := contracts.Validate("NativeScrollRequest", value); err != nil {
		return contracts.NativeOperationOutcome{}, errors.New("NATIVE_SCROLL_REQUEST_INVALID")
	}
	if err := uiselect.ValidatePortable(request.Selector); err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	if request.Container != nil {
		if err := uiselect.ValidatePortable(request.Container); err != nil {
			return contracts.NativeOperationOutcome{}, err
		}
	}
	bounded, cancel, err := nativeBudget(ctx, request.TimeoutMs, 30000)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	defer cancel()
	operation, prior, err := a.beginNativeOperation(bounded, workspace, hold, attempt, "scroll", request.OperationID, value)
	if operation == nil || err != nil {
		return prior, err
	}

	direction := request.Direction
	if direction == "" {
		direction = "up"
	}
	action := map[string]any{"kind": "scrollUntil", "direction": direction, "until": request.Selector}
	if request.MaxSwipes != nil {
		action["maxSwipes"] = *request.MaxSwipes
	}
	timeout := request.TimeoutMs
	if timeout == 0 {
		timeout = 30000
	}
	params := map[string]any{"action": action, "timeoutMs": timeout}
	if request.Container != nil {
		// An explicit container identifies the gesture region, including custom
		// views without AX scroll actions. Only inferred regions need that fact;
		// the device still resolves this exact scope and proves until visible.
		params["target"] = map[string]any{"selector": request.Container}
	}
	app := request.App
	if app == "" {
		app, err = a.providers[operation.scope.device.Platform].AppContext(bounded, operation.scope.device)
		if err != nil {
			return operation.finish(ctx, "failed", err)
		}
	}
	params["app"] = app
	if request.Verify.Kind != "" {
		raw, _ := json.Marshal(request.Verify)
		var verify map[string]any
		_ = contracts.DecodeJSON(raw, &verify)
		if request.Verify.Kind == "valueEquals" {
			verify["value"] = request.Verify.Value
		}
		params["verify"] = verify
	}
	if request.Capture != "" {
		params["capture"] = request.Capture
	}
	return operation.finishAct(bounded, params)
}
