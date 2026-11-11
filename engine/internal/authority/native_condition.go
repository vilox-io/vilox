package authority

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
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
	Deadline     *NativeConditionDeadline
}

// Deadline is a failed eventual predicate, not a current observation. Its last
// completed sample explains what was seen before this assertion cancelled a
// later read. It grants no input permission and does not hide the read error.
type NativeConditionDeadline struct {
	LastCompleted contracts.Observation
}

var errNativeConditionDeadline = errors.New("NATIVE_CONDITION_DEADLINE")

// CheckNativeCondition uses the same semantic reader as property reads. An
// explicit timeout waits for the predicate; zero keeps a one-sample check.
func (a *Authority) CheckNativeCondition(ctx context.Context, workspace, hold, attempt string, request contracts.NativeWaitRequest) (NativeConditionRead, func(), error) {
	result := NativeConditionRead{EvidenceRefs: []string{}}
	if err := contracts.Validate("NativeWaitRequest", request); err != nil {
		return result, nil, err
	}
	queries := []any{}
	if request.Condition != "keyboardVisible" {
		if err := uiselect.ValidatePortable(request.Selector); err != nil {
			return result, nil, err
		}
		queries = append(queries, request.Selector)
	}
	bounded := ctx
	if request.TimeoutMs != 0 {
		var cancel context.CancelFunc
		var err error
		bounded, cancel, err = nativeBudgetWithCause(ctx, request.TimeoutMs, 10000, errNativeConditionDeadline)
		if err != nil {
			return result, nil, err
		}
		defer cancel()
	}
	scope, err := a.nativeScope(bounded, workspace, hold, attempt)
	if err != nil {
		return result, nil, err
	}
	if err := scope.bindConditionApp(bounded, request.App); err != nil {
		return result, nil, err
	}
	bounded = executiontrace.Bind(bounded, attempt, scope.device.DeviceID)
	defer executiontrace.Stage(bounded, "native.condition.total")()
	condition := request.Condition
	if condition == "" {
		condition = "visible"
	}
	policy, err := scope.readiness(queries, condition)
	if err != nil {
		return result, nil, err
	}
	policy.capture.Fields = policy.readFields
	policy.capture.Keyboard = condition == "keyboardVisible"
	var source json.RawMessage
	var capturedAt, invalidatedAt string
	publish := func(readErr error, stage, readStartedAt, failedAt string) (NativeConditionRead, func(), error) {
		if readErr != nil {
			// Only this assertion's own deadline may conclude an eventual
			// mismatch from its last validated sample. Caller cancellation,
			// transport failure and invalidated captures remain unavailable.
			var interrupted *nativeReadInterrupted
			drained := !errors.As(readErr, &interrupted) || interrupted.drain == nil
			if errors.Is(readErr, errNativeConditionDeadline) && nativeConditionDeadlineOnly(readErr) && ctx.Err() == nil && drained &&
				invalidatedAt == "" && result.State.CaptureSeq != "" && !result.Matched && result.ConditionErr == nil {
				result.Deadline = &NativeConditionDeadline{LastCompleted: result.State}
			}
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
			if result.Deadline != nil {
				deadline, _ := bounded.Deadline()
				body["predicateOutcome"] = map[string]any{"status": "not-observed-before-deadline",
					"deadline": deadline.UTC().Format(time.RFC3339Nano), "lastCompletedAt": capturedAt}
			}
			// Reuse the bounded settlement convention for already completed
			// evidence only. No native read inherits this detached context.
			var cancel context.CancelFunc
			persist, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
		}
		item, release, evidenceErr := a.Evidence.PutPinned(persist, workspace, "native-condition", evidence.JSON(body))
		if evidenceErr != nil {
			result.Deadline = nil
			return result, nil, errors.Join(readErr, evidenceErr)
		}
		result.EvidenceRefs = []string{item.EvidenceID}
		return result, release, readErr
	}
	for {
		if err := bounded.Err(); err != nil {
			return publish(errors.Join(err, context.Cause(bounded)), "deadline", "", store.Now())
		}
		started := time.Now()
		state, readErr := scope.readFacts(bounded, policy.complete, policy.capture)
		finishedAt := store.Now()
		// Launch acceptance may precede the target App's foreground window.
		// Only this exact rejection carries a validated current sample; joined
		// errors and failed native reads remain unavailable. Foreign App facts
		// never satisfy even negative visibility or keyboard expectations.
		outsideApp := readErr == errNativeAppOutOfScope
		if outsideApp {
			readErr = nil
		}
		if readErr != nil {
			if nativeConditionCaptureInvalidated(readErr) {
				result.State = contracts.Observation{}
				invalidatedAt = finishedAt
			}
			if request.TimeoutMs == 0 || !scope.resampleCapture(readErr) {
				return publish(readErr, "read", started.UTC().Format(time.RFC3339Nano), finishedAt)
			}
		} else {
			result.State = state
			capturedAt, invalidatedAt = finishedAt, ""
			source = evidence.JSON(map[string]any{"captureSeq": state.CaptureSeq, "appContext": state.AppContext,
				"sessionId": state.SessionID, "viewport": state.Viewport, "tree": state.Tree,
				"treeStructure": state.TreeStructure, "treeComplete": state.TreeComplete, "keyboardVisible": state.KeyboardVisible,
				"captureStartedAt": started.UTC().Format(time.RFC3339Nano), "capturedAt": capturedAt})
			predicate := executiontrace.Stage(bounded, "selector.predicate")
			result.Matched, result.ConditionErr = false, nil
			if !outsideApp {
				result.Matched, result.ConditionErr = NativeCondition(state, request)
			}
			predicate()
			// Preserve unavailable fields as source evidence. The check owner
			// reports their predicate error; they never become false or retry.
			if result.ConditionErr != nil || result.Matched || request.TimeoutMs == 0 {
				break
			}
		}
		if err := waitNativePoll(bounded, started); err != nil {
			return publish(errors.Join(err, context.Cause(bounded)), "poll", started.UTC().Format(time.RFC3339Nano), store.Now())
		}
	}
	if err := ctx.Err(); err != nil {
		return publish(err, "completion", "", store.Now())
	}
	return publish(nil, "", "", "")
}

// Resampling may end with cancellation or another read failure after a proven
// changed capture. Retain that invalidation without changing the outer failure
// code, which determines whether the caller may continue reading.
func nativeConditionCaptureInvalidated(err error) bool {
	if err == errNativeFrameIdentityChanged {
		return true
	}
	if failure, ok := err.(*providers.NativeReadFailure); ok && providers.NativeReadFailureCode(failure) == "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
		return true
	}
	switch typed := err.(type) {
	case interface{ Unwrap() []error }:
		for _, cause := range typed.Unwrap() {
			if nativeConditionCaptureInvalidated(cause) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return nativeConditionCaptureInvalidated(typed.Unwrap())
	}
	return false
}

// A coincident deadline cannot replace an independent read failure. Transparent
// wrappers retain their causes; every leaf must belong to this cancellation.
func nativeConditionDeadlineOnly(err error) bool {
	if err == errNativeConditionDeadline || err == context.DeadlineExceeded {
		return true
	}
	switch typed := err.(type) {
	case interface{ Unwrap() []error }:
		causes := typed.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !nativeConditionDeadlineOnly(cause) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		if cause := typed.Unwrap(); cause != nil {
			return nativeConditionDeadlineOnly(cause)
		}
	}
	return false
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
