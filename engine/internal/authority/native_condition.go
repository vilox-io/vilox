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

// A condition read is evidence of native state, never an input observation.
// Its State has no observation ID, hit-point bindings or screenshot permission.
type NativeConditionRead struct {
	State        contracts.Observation
	Matched      bool
	ConditionErr error
	EvidenceRefs []string
}

// CheckNativeCondition uses the same semantic reader as property reads. An
// explicit timeout waits for the predicate; zero keeps a one-sample check.
func (a *Authority) CheckNativeCondition(ctx context.Context, workspace, hold, attempt string, request contracts.NativeWaitRequest) (NativeConditionRead, func(), error) {
	result := NativeConditionRead{EvidenceRefs: []string{}}
	if err := contracts.Validate("NativeWaitRequest", request); err != nil {
		return result, nil, err
	}
	if err := uiselect.ValidatePortable(request.Selector); err != nil {
		return result, nil, err
	}
	bounded := ctx
	if request.TimeoutMs != 0 {
		var cancel context.CancelFunc
		var err error
		bounded, cancel, err = nativeBudget(ctx, request.TimeoutMs, 10000)
		if err != nil {
			return result, nil, err
		}
		defer cancel()
	}
	scope, err := a.nativeScope(bounded, workspace, hold, attempt)
	if err != nil {
		return result, nil, err
	}
	bounded = executiontrace.Bind(bounded, attempt, scope.device.DeviceID)
	defer executiontrace.Stage(bounded, "native.condition.total")()
	condition := request.Condition
	if condition == "" {
		condition = "visible"
	}
	policy, err := scope.readiness([]any{request.Selector}, "visible", condition)
	if err != nil {
		return result, nil, err
	}
	policy.capture.Fields = policy.readFields
	for {
		started := time.Now()
		state, readErr := scope.readFacts(bounded, policy.complete, policy.capture)
		if readErr != nil {
			if request.TimeoutMs == 0 || ObservationFailureCode(readErr) != "OBSERVATION_CAPTURE_CHANGED" {
				return result, nil, readErr
			}
			result.State = contracts.Observation{}
		} else {
			result.State = state
			predicate := executiontrace.Stage(bounded, "selector.predicate")
			result.Matched, result.ConditionErr = NativeCondition(state, request)
			predicate()
			// Preserve unavailable fields as source evidence. The check owner
			// reports their predicate error; they never become false or retry.
			if result.ConditionErr != nil || result.Matched || request.TimeoutMs == 0 {
				break
			}
		}
		if err := waitNativePoll(bounded, started); err != nil {
			// A completed nonmatching sample can prove a failed condition. A
			// cancelled caller or a discarded capture cannot provide that proof.
			if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || result.State.CaptureSeq == "" {
				return result, nil, err
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return result, nil, err
	}
	state := result.State
	item, release, err := a.Evidence.PutPinned(ctx, workspace, "native-condition", evidence.JSON(map[string]any{
		"request": request, "deviceId": scope.device.DeviceID, "holdId": hold,
		"afterInput": scope.inputs.AfterInput, "observedAt": store.Now(),
		"source": map[string]any{"captureSeq": state.CaptureSeq, "appContext": state.AppContext,
			"sessionId": state.SessionID, "viewport": state.Viewport, "tree": state.Tree,
			"treeStructure": state.TreeStructure, "treeComplete": state.TreeComplete},
	}))
	if err != nil {
		return result, nil, err
	}
	result.EvidenceRefs = []string{item.EvidenceID}
	return result, release, nil
}
