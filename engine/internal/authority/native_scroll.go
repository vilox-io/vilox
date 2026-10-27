package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

func swipePoints(box []int64, direction string) map[string]any {
	x, y := (box[0]+box[2])/2, (box[1]+box[3])/2
	left, right := box[0]+(box[2]-box[0])/5, box[2]-(box[2]-box[0])/5
	top, bottom := box[1]+(box[3]-box[1])/5, box[3]-(box[3]-box[1])/5
	var from, to []int64
	switch direction {
	case "down":
		from, to = []int64{x, top}, []int64{x, bottom}
	case "left":
		from, to = []int64{right, y}, []int64{left, y}
	case "right":
		from, to = []int64{left, y}, []int64{right, y}
	default:
		from, to = []int64{x, bottom}, []int64{x, top}
	}
	return map[string]any{"from": from, "to": to, "durationMs": int64(400)}
}
func (a *Authority) ScrollNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeScrollRequest) (contracts.NativeOperationOutcome, error) {
	if err := contracts.Validate("NativeScrollRequest", request); err != nil {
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
	operation, prior, err := a.beginNativeOperation(bounded, workspace, hold, attempt, "scroll", request.OperationID, request)
	if operation == nil || err != nil {
		return prior, err
	}
	queries := []any{request.Selector}
	if request.Container != nil {
		queries = append(queries, request.Container)
	}
	policy, err := operation.scope.readiness(queries, "scrollable")
	if err != nil {
		return operation.finish(ctx, "failed", err)
	}
	policy.capture.Keyboard = true
	maxSwipes := int64(12)
	if request.MaxSwipes != nil {
		maxSwipes = *request.MaxSwipes
	}
	direction := request.Direction
	if direction == "" {
		direction = "up"
	}
	for swipes := int64(0); ; {
		var surface uiselect.ScrollSurface
		observation, err := operation.scope.waitCapture(bounded, true, policy, func(obs contracts.Observation) (string, bool, error) {
			var err error
			surface, err = uiselect.ScrollTarget(obs, request.Selector, request.Container)
			ready := surface.Signature != "" && (surface.TargetVisible || surface.AllowsScroll(direction))
			return surface.Signature, ready, err
		})
		if err != nil {
			return operation.finish(ctx, "failed", err)
		}
		if err = bounded.Err(); err != nil {
			return operation.finish(ctx, "failed", err)
		}
		if surface.TargetVisible {
			status := "succeeded"
			if swipes == 0 {
				status = "noop"
			}
			return operation.finish(ctx, status, nil)
		}
		if swipes >= maxSwipes {
			return operation.finish(ctx, "partial", errors.New("LOCATOR_SCROLL_LIMIT"))
		}
		if err = operation.input(bounded, "swipe", swipePoints(surface.Bounds, direction), observation); err != nil {
			if errors.Is(err, errNativeTargetChanged) {
				continue
			}
			return operation.finish(ctx, "failed", err)
		}
		swipes++
	}
}
