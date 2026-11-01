package authority

import (
	"context"
	"encoding/json"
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
// A failed read clears State; EvidenceRefs may retain a historical diagnostic.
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
	var source json.RawMessage
	var capturedAt, invalidatedAt string
	publish := func(readErr error, stage, readStartedAt, failedAt string) (NativeConditionRead, func(), error) {
		if readErr != nil {
			// The retained sample is diagnostic history, never the state after
			// an interrupted read or a changed capture.
			result.State, result.Matched, result.ConditionErr = contracts.Observation{}, false, nil
		}
		if len(source) == 0 {
			return result, nil, readErr
		}
		body := map[string]any{
			"request": request, "deviceId": scope.device.DeviceID, "holdId": hold,
			"attemptId": attempt, "afterInput": scope.inputs.AfterInput,
			"observedAt": capturedAt, "source": source,
		}
		persist := ctx
		if readErr != nil {
			body["diagnosticOnly"], body["sourceCurrent"] = true, false
			body["readError"] = map[string]any{"code": ObservationFailureCode(readErr), "causes": nativeConditionErrorCauses(readErr),
				"stage": stage, "startedAt": readStartedAt, "finishedAt": failedAt}
			if invalidatedAt != "" {
				body["sourceInvalidated"] = map[string]any{"code": "OBSERVATION_CAPTURE_CHANGED", "at": invalidatedAt}
			}
			// Reuse the bounded settlement convention for already completed
			// evidence only. No native read inherits this detached context.
			var cancel context.CancelFunc
			persist, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
		}
		item, release, evidenceErr := a.Evidence.PutPinned(persist, workspace, "native-condition", evidence.JSON(body))
		if evidenceErr != nil {
			return result, nil, errors.Join(readErr, evidenceErr)
		}
		result.EvidenceRefs = []string{item.EvidenceID}
		return result, release, readErr
	}
	for {
		started := time.Now()
		state, readErr := scope.readFacts(bounded, policy.complete, policy.capture)
		finishedAt := store.Now()
		if readErr != nil {
			result.State = contracts.Observation{}
			if ObservationFailureCode(readErr) == "OBSERVATION_CAPTURE_CHANGED" {
				invalidatedAt = finishedAt
			}
			if request.TimeoutMs == 0 || ObservationFailureCode(readErr) != "OBSERVATION_CAPTURE_CHANGED" {
				return publish(readErr, "read", started.UTC().Format(time.RFC3339Nano), finishedAt)
			}
		} else {
			result.State = state
			capturedAt, invalidatedAt = finishedAt, ""
			source = evidence.JSON(map[string]any{"captureSeq": state.CaptureSeq, "appContext": state.AppContext,
				"sessionId": state.SessionID, "viewport": state.Viewport, "tree": state.Tree,
				"treeStructure": state.TreeStructure, "treeComplete": state.TreeComplete,
				"captureStartedAt": started.UTC().Format(time.RFC3339Nano), "capturedAt": capturedAt})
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
				return publish(err, "poll", started.UTC().Format(time.RFC3339Nano), store.Now())
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return publish(err, "completion", "", store.Now())
	}
	return publish(nil, "", "", "")
}

func nativeConditionErrorCauses(err error) []string {
	causes := []string{err.Error()}
	switch typed := err.(type) {
	case interface{ Unwrap() []error }:
		for _, cause := range typed.Unwrap() {
			causes = append(causes, nativeConditionErrorCauses(cause)...)
		}
	case interface{ Unwrap() error }:
		if cause := typed.Unwrap(); cause != nil {
			causes = append(causes, nativeConditionErrorCauses(cause)...)
		}
	}
	return causes
}
