package authority

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/executiontrace"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
)

// ReadNative reads a value, not an input anchor. Its evidence is pinned until
// the caller has linked it to the attempt/manual owner. A read ID is never
// published as an Observation and cannot authorize a later native input.
func (a *Authority) ReadNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeReadRequest) (contracts.NativeReadResult, func(), error) {
	ctx = executiontrace.Bind(ctx, attempt, "")
	defer executiontrace.Stage(ctx, "native.read.total")()
	result := contracts.NativeReadResult{ReadID: store.ID("read"), Property: request.Property, EvidenceRefs: []string{}}
	if err := contracts.Validate("NativeReadRequest", request); err != nil {
		return result, nil, err
	}
	if request.Wait && request.TimeoutMs != nil && *request.TimeoutMs > 0 {
		var cancel context.CancelFunc
		var err error
		ctx, cancel, err = nativeBudget(ctx, *request.TimeoutMs, 0)
		if err != nil {
			return result, nil, err
		}
		defer cancel()
	}
	queries := []any{}
	if request.Selector != nil {
		if err := uiselect.ValidatePortable(request.Selector); err != nil {
			return result, nil, err
		}
		queries = append(queries, request.Selector)
	}
	scope, err := a.nativeScope(ctx, workspace, hold, attempt)
	if err != nil {
		return result, nil, err
	}
	ctx = executiontrace.Bind(ctx, attempt, scope.device.DeviceID)
	policy, err := scope.readiness(queries, request.Property)
	if err != nil {
		return result, nil, err
	}
	policy.capture.Keyboard = request.Property == "keyboardVisible"
	policy.capture.Fields = policy.readFields
	var state contracts.Observation
	for {
		started := time.Now()
		state, err = scope.readFacts(ctx, policy.complete, policy.capture)
		if err != nil {
			if request.Wait && errors.Is(err, context.DeadlineExceeded) {
				return result, nil, errors.New("LOCATOR_READ_TIMEOUT")
			}
			return result, nil, err
		}
		result.Available, result.Value, result.Code = false, nil, ""
		if request.Property == "keyboardVisible" {
			if state.KeyboardVisible != nil {
				result.Available, result.Value = true, *state.KeyboardVisible
			} else {
				result.Code = "KEYBOARD_STATE_UNAVAILABLE"
			}
		} else {
			resolved := executiontrace.Stage(ctx, "selector.resolve")
			resolution, err := uiselect.Resolve(state, request.Selector)
			resolved()
			if err != nil {
				return result, nil, err
			}
			switch {
			case !resolution.Complete:
				result.Code = "SELECTOR_RESOLUTION_UNVERIFIED"
			case request.Property == "count":
				result.Available, result.Value = true, int64(len(resolution.Nodes))
			case len(resolution.Nodes) > 1:
				return result, nil, errors.New("LOCATOR_AMBIGUOUS")
			case len(resolution.Nodes) == 0:
				result.Code = "LOCATOR_NOT_FOUND"
			default:
				result.Value, result.Available = uiselect.Attribute(resolution.Nodes[0], request.Property)
				if !result.Available {
					result.Value, result.Code = nil, "ATTRIBUTE_UNAVAILABLE"
				}
			}
		}
		if !request.Wait || result.Available {
			break
		}
		if result.Code != "LOCATOR_NOT_FOUND" {
			// An incomplete query or an unsupported/protected attribute cannot
			// become an ordinary absence wait or an invented undefined value.
			return result, nil, errors.New(result.Code)
		}
		if request.TimeoutMs != nil && *request.TimeoutMs == 0 {
			return result, nil, errors.New("LOCATOR_READ_TIMEOUT")
		}
		if err = waitNativePoll(ctx, started); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				err = errors.New("LOCATOR_READ_TIMEOUT")
			}
			return result, nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return result, nil, err
	}
	// Preserve the actual state/query/result as read evidence. It exposes no
	// PNG, native hit-point bindings, or input permission for transient node IDs.
	body := evidence.JSON(map[string]any{
		"request": request, "result": result, "deviceId": scope.device.DeviceID,
		"holdId": hold, "afterInput": scope.inputs.AfterInput, "observedAt": store.Now(),
		"source": map[string]any{"captureSeq": state.CaptureSeq, "appContext": state.AppContext,
			"sessionId": state.SessionID, "viewport": state.Viewport, "tree": state.Tree,
			"treeStructure": state.TreeStructure, "treeComplete": state.TreeComplete, "keyboardVisible": state.KeyboardVisible},
	})
	published := executiontrace.Stage(ctx, "evidence.publish_read")
	item, release, err := a.Evidence.PutPinned(ctx, workspace, "native-read", body)
	published()
	if err != nil {
		return result, nil, err
	}
	result.EvidenceRefs = append(scope.evidence, item.EvidenceID)
	return result, release, nil
}
