package authority

import (
	"context"
	"dev.vilox/engine/internal/errs"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
)

// nativeScope is a read/input generation binding within the existing hold. It
// neither owns the device nor serializes a second execution lane.
type nativeScope struct {
	authority                    *Authority
	workspace, attempt           string
	hold                         contracts.Hold
	device                       contracts.Device
	inputs                       store.InputState
	targetApp                    string
	app, viewport, treeStructure string
	sequence                     uint64
	capture                      *contracts.Observation
	observations, evidence       []string
	record                       func(context.Context, contracts.Observation) error
}

func (a *Authority) nativeScope(ctx context.Context, workspace, hold, attempt string) (*nativeScope, error) {
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return nil, err
	}
	observed, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return nil, err
	}
	if h.State != "active" || observed.HoldID != h.HoldID || h.Epoch != observed.Epoch {
		return nil, errors.New("HOLD_NOT_ACTIVE")
	}
	if observed.ActiveInputID != "" {
		return nil, errors.New("DEVICE_BUSY")
	}
	if _, err = a.inputPolicy(ctx, workspace, attempt, h); err != nil {
		return nil, err
	}
	if err = requireConnectedControl(observed); err != nil {
		return nil, err
	}
	lane := a.lane(h.DeviceID)
	if err := lane.LockContext(ctx); err != nil {
		return nil, err
	}
	defer lane.Unlock()
	h, err = a.Hold(ctx, hold, workspace)
	if err != nil {
		return nil, err
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return nil, err
	}
	if h.State != "active" || d.HoldID != h.HoldID || h.Epoch != d.Epoch {
		return nil, errors.New("HOLD_NOT_ACTIVE")
	}
	if !sameControlConnection(observed, d) {
		return nil, errors.New("ACTIONABILITY_IDENTITY_CHANGED")
	}
	if d.Fenced {
		return nil, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if err = requireConnectedControl(d); err != nil {
		return nil, err
	}
	if _, err = a.inputPolicy(ctx, workspace, attempt, h); err != nil {
		return nil, err
	}
	state, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	if err != nil {
		return nil, err
	}
	if state.Pending || d.ActiveInputID != "" {
		return nil, errors.New("DEVICE_BUSY")
	}
	return &nativeScope{authority: a, workspace: workspace, attempt: attempt, hold: h, device: d, inputs: state, observations: []string{}, evidence: []string{}}, nil
}
func addRefs(current []string, refs ...string) []string {
	for _, ref := range refs {
		if ref != "" && !containsString(current, ref) {
			current = append(current, ref)
		}
	}
	return current
}
func (s *nativeScope) read(ctx context.Context, options providers.CaptureOptions) (contracts.Observation, error) {
	if err := ctx.Err(); err != nil {
		return contracts.Observation{}, err
	}
	observation, err := s.authority.Observe(ctx, s.workspace, s.hold.HoldID, contracts.ObserveTree, options)
	if observation.ObsID != "" {
		s.observations = addRefs(s.observations, observation.ObsID)
		s.evidence = addRefs(s.evidence, observation.TreeRef, observation.ScreenshotRef)
		if s.record != nil {
			if saveErr := s.record(context.WithoutCancel(ctx), observation); saveErr != nil {
				return observation, saveErr
			}
		}
	}
	if err != nil {
		return observation, err
	}
	return observation, s.acceptFrame(ctx, observation)
}

// candidateState checks the existing device lane before and after a read. A
// nonzero receipt time is supplied only after validating that native response.
func (s *nativeScope) candidateState(ctx context.Context, received time.Time) (store.InputState, error) {
	lane := s.authority.lane(s.device.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	return s.candidateStateLocked(ctx, received)
}

func (s *nativeScope) candidateStateLocked(ctx context.Context, received time.Time) (store.InputState, error) {
	var current contracts.Device
	revision, err := s.authority.Store.Get(ctx, "device", s.device.DeviceID, &current)
	if err != nil {
		return store.InputState{}, err
	}
	holder, err := s.authority.Hold(ctx, s.hold.HoldID, s.workspace)
	if err != nil {
		return store.InputState{}, err
	}
	if !sameControlConnection(current, s.device) || holder.State != "active" || current.HoldID != s.hold.HoldID || holder.Epoch != current.Epoch {
		return store.InputState{}, errors.New("ACTIONABILITY_IDENTITY_CHANGED")
	}
	if current.Fenced {
		return store.InputState{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	state, err := s.authority.Store.InputState(ctx, s.hold.OwnerID, s.device.DeviceID)
	if err != nil {
		return state, err
	}
	if state != s.inputs || state.Pending || current.ActiveInputID != "" {
		return state, errors.New("ACTIONABILITY_INPUT_CHANGED")
	}
	if !received.IsZero() {
		// A matching candidate proves this connection is live, without
		// granting input admission or publishing a capture. Refresh only
		// near the existing monitor boundary, not on every readiness poll.
		if (current.Control.Status != "connected" || !factRefreshAt(current.Control.CheckedAt, received).After(received)) &&
			confirmControl(&current, s.device, received.Format(time.RFC3339Nano), "validated candidate returned on the pinned native connection") {
			if err = s.authority.saveDeviceFacts(ctx, current, &revision, "device.control_changed"); err != nil {
				return state, err
			}
		}
		if err = RequireControl(current); err != nil {
			return state, err
		}
	} else if err = requireConnectedControl(current); err != nil {
		return state, err
	}
	return state, nil
}

// Facts are transient native state, never a retained input Observation. The
// plan chooses candidate or complete tree facts before any I/O; both sources
// use the same ownership, cancellation and changed-capture boundary.
func (s *nativeScope) readFacts(ctx context.Context, complete bool, options providers.CaptureOptions) (result contracts.Observation, readErr error) {
	ctx = executiontrace.Bind(ctx, s.attempt, s.device.DeviceID)
	defer executiontrace.Stage(ctx, "capture.facts")()
	defer func() {
		// Local admission and acceptance reads may return only ctx.Err().
		// Preserve their cancellation owner without attributing wrapped native
		// failures or independent domain errors to this context's deadline.
		if readErr != nil && readErr == ctx.Err() {
			readErr = errors.Join(readErr, context.Cause(ctx))
		}
	}()
	releaseNative, err := s.authority.nativeTurn(ctx, s.device.DeviceID)
	if err != nil {
		return contracts.Observation{}, err
	}
	defer releaseNative()
	if _, err := s.authority.inputPolicy(ctx, s.workspace, s.attempt, s.hold); err != nil {
		return contracts.Observation{}, err
	}
	before, err := s.candidateState(ctx, time.Time{})
	if err != nil {
		return contracts.Observation{}, err
	}
	provider := s.authority.providers[s.device.Platform]
	if provider == nil {
		return contracts.Observation{}, errors.New("PROVIDER_UNAVAILABLE")
	}
	method := "candidate"
	reader := func(ctx context.Context, device contracts.Device) (contracts.NativeCandidate, error) {
		return provider.ObserveCandidate(ctx, device, options)
	}
	if complete {
		method = "observe"
		reader = func(ctx context.Context, device contracts.Device) (contracts.NativeCandidate, error) {
			raw, err := provider.Observe(ctx, device, contracts.ObserveTree, options)
			if err != nil {
				return contracts.NativeCandidate{}, err
			}
			if raw.Projection != contracts.ObserveTree {
				return contracts.NativeCandidate{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", errors.New("NATIVE_OBSERVATION_PROJECTION_MISMATCH")}
			}
			if err = providers.ValidateObservation(raw, device); err != nil {
				return contracts.NativeCandidate{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", err}
			}
			return contracts.NativeCandidate{CaptureSeq: raw.CaptureSeq, SessionID: raw.SessionID,
				AppContext: raw.AppContext, Viewport: raw.Viewport, Tree: raw.Tree, TreeStructure: raw.TreeStructure,
				TreeComplete: raw.TreeComplete != nil && *raw.TreeComplete, KeyboardVisible: raw.KeyboardVisible}, nil
		}
	}
	candidate, err := readNativeCapture(ctx, s.authority, s.workspace, s.hold.HoldID, s.device, method, func() (contracts.NativeCandidate, error) {
		return readOwnedNative(ctx, s.authority, s.workspace, s.hold, s.device, s.attempt, method, reader)
	})
	received := time.Now()
	if err != nil {
		return contracts.Observation{}, err
	}
	if err = providers.ValidateCandidate(candidate, s.device, options); err != nil {
		return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", err}
	}
	return s.acceptCandidate(ctx, candidate, received, before)
}

// Validation and frame acceptance share one state-lane generation. No cached
// identity survives an unlock: Stop, connection and input changes are reread
// after the device response, before any native facts enter the scope.
func (s *nativeScope) acceptCandidate(ctx context.Context, candidate contracts.NativeCandidate, received time.Time, before store.InputState) (contracts.Observation, error) {
	policy, err := s.authority.inputPolicy(ctx, s.workspace, s.attempt, s.hold)
	if err != nil {
		return contracts.Observation{}, err
	}
	lane := s.authority.lane(s.device.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	after, err := s.candidateStateLocked(ctx, received)
	if err != nil {
		return contracts.Observation{}, err
	}
	if before != after {
		return contracts.Observation{}, errors.New("ACTIONABILITY_INPUT_CHANGED")
	}
	treeComplete := candidate.TreeComplete
	projected := contracts.Observation{DeviceID: s.device.DeviceID, Epoch: s.device.Epoch, SessionID: candidate.SessionID,
		AppContext: candidate.AppContext, Viewport: candidate.Viewport, Tree: candidate.Tree, TreeStructure: candidate.TreeStructure,
		TreeComplete: &treeComplete, KeyboardVisible: candidate.KeyboardVisible, CaptureSeq: candidate.CaptureSeq,
		StudioInstanceID: s.authority.studioInstance, AfterSettled: true, InputStateHash: observedInputHash(s.hold.OwnerID, s.device.DeviceID, after), Origin: observationOrigin(s.device, s.hold.HoldID), Projection: contracts.ObserveTree}
	return projected, s.acceptFrameContent(ctx, policy.workspace, projected)
}
func (s *nativeScope) acceptFrame(ctx context.Context, observation contracts.Observation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	policy, err := s.authority.inputPolicy(ctx, s.workspace, s.attempt, s.hold)
	if err != nil {
		return err
	}
	lane := s.authority.lane(s.device.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	current, err := s.authority.Device(ctx, s.device.DeviceID)
	if err != nil {
		return err
	}
	state, err := s.authority.Store.InputState(ctx, s.hold.OwnerID, s.device.DeviceID)
	if err != nil {
		return err
	}
	if state != s.inputs || state.Pending || current.ActiveInputID != "" {
		return errors.New("ACTIONABILITY_INPUT_CHANGED")
	}
	holder, err := s.authority.Hold(ctx, s.hold.HoldID, s.workspace)
	if err != nil {
		return err
	}
	if !sameControlConnection(current, s.device) || holder.State != "active" || current.HoldID != s.hold.HoldID || !matchesObservationOrigin(observation, s.device, s.hold.HoldID) {
		return errors.New("ACTIONABILITY_IDENTITY_CHANGED")
	}
	if current.Fenced {
		return &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	return s.acceptFrameContent(ctx, policy.workspace, observation)
}

var errNativeAppOutOfScope = errors.New("APP_CONTEXT_OUT_OF_SCOPE")

// A validated frame can invalidate the previous App/window binding without
// changing the session, input generation or ownership of this read.
var errNativeFrameIdentityChanged = &observationError{"OBSERVATION_CAPTURE_CHANGED", errors.New("ACTIONABILITY_FRAME_IDENTITY_CHANGED")}

// Conditions name their target like actions do. AllowedApps grants access;
// it never makes an unrelated foreground window the implicit predicate target.
func (s *nativeScope) bindConditionApp(ctx context.Context, app string) error {
	policy, err := s.authority.inputPolicy(ctx, s.workspace, s.attempt, s.hold)
	if err != nil {
		return err
	}
	primary := policy.workspace.Apps[s.device.Platform]
	s.targetApp = app
	if s.targetApp == "" {
		s.targetApp = primary
	}
	if s.targetApp == "" {
		return errors.New("WORKSPACE_APP_NOT_DECLARED")
	}
	if s.targetApp != primary && !containsString(policy.workspace.AllowedApps[s.device.Platform], s.targetApp) {
		return errNativeAppOutOfScope
	}
	return nil
}

func (s *nativeScope) resampleCapture(err error) bool {
	if err == errNativeFrameIdentityChanged {
		// A following independent sample must establish the new frame binding.
		// Keep sequence/content validation across the discarded transition.
		s.app, s.viewport, s.treeStructure = "", "", ""
	}
	return ObservationFailureCode(err) == "OBSERVATION_CAPTURE_CHANGED"
}

// Called only after ownership and input generation were checked under the
// state lane. Keep the frame's identity/sequence contract common to both reads.
func (s *nativeScope) acceptFrameContent(ctx context.Context, policy contracts.Workspace, observation contracts.Observation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !observation.AfterSettled || observation.InputStateHash != observedInputHash(s.hold.OwnerID, s.device.DeviceID, s.inputs) {
		return errors.New("ACTIONABILITY_INPUT_CHANGED")
	}
	sequence, err := strconv.ParseUint(observation.CaptureSeq, 10, 64)
	if err != nil || sequence == 0 {
		return errors.New("ACTIONABILITY_OBSERVATION_INVALID")
	}
	if sequence < s.sequence {
		return errors.New("ACTIONABILITY_CAPTURE_REGRESSED")
	}
	// Scope rejection still returns a validated native sample to an eventual
	// condition. Check capture identity before distinguishing that unmet scope
	// from read failures; a reused sequence cannot describe different facts.
	if sequence == s.sequence && s.capture != nil &&
		(observation.AppContext != s.capture.AppContext || observation.TreeStructure != s.capture.TreeStructure ||
			!reflect.DeepEqual(observation.Viewport, s.capture.Viewport) ||
			!reflect.DeepEqual(observation.Tree, s.capture.Tree) ||
			!reflect.DeepEqual(observation.TreeComplete, s.capture.TreeComplete) ||
			!reflect.DeepEqual(observation.KeyboardVisible, s.capture.KeyboardVisible)) {
		return errors.New("ACTIONABILITY_CAPTURE_CONFLICT")
	}
	s.sequence = sequence
	s.capture = &observation
	if observation.AppContext == "" || observation.AppContext != policy.Apps[s.device.Platform] && !containsString(policy.AllowedApps[s.device.Platform], observation.AppContext) ||
		s.targetApp != "" && observation.AppContext != s.targetApp {
		if trace := executiontrace.TraceID(ctx); trace != "" {
			slog.WarnContext(ctx, "native_app_scope_rejected", "traceId", trace, "attemptId", s.attempt,
				"deviceId", s.device.DeviceID, "captureSeq", observation.CaptureSeq,
				"observedApp", observation.AppContext, "expectedApp", policy.Apps[s.device.Platform])
		}
		return errNativeAppOutOfScope
	}
	view, err := json.Marshal(observation.Viewport)
	if err != nil {
		return err
	}
	if s.app == "" {
		s.app, s.viewport, s.treeStructure = observation.AppContext, string(view), observation.TreeStructure
	}
	if observation.AppContext != s.app || string(view) != s.viewport || observation.TreeStructure != s.treeStructure {
		return errNativeFrameIdentityChanged
	}
	return nil
}

// Actions inherit an existing owner deadline. Only standalone/manual entry
// points without an owner deadline receive the default operation budget.
func nativeActionBudget(ctx context.Context, milliseconds int64) (context.Context, context.CancelFunc, error) {
	if milliseconds == 0 {
		if _, bounded := ctx.Deadline(); bounded {
			child, cancel := context.WithCancel(ctx)
			return child, cancel, nil
		}
	}
	return nativeBudget(ctx, milliseconds, 30000)
}

// The native protocol takes a relative budget. Spend admission/observation time
// before converting, and preserve the same parent deadline for every child.
func nativeActionRemaining(ctx context.Context) int64 {
	deadline, _ := ctx.Deadline()
	return max(int64(1), time.Until(deadline).Milliseconds())
}

func nativeBudget(ctx context.Context, milliseconds, fallback int64) (context.Context, context.CancelFunc, error) {
	return nativeBudgetWithCause(ctx, milliseconds, fallback, context.DeadlineExceeded)
}

func nativeBudgetWithCause(ctx context.Context, milliseconds, fallback int64, cause error) (context.Context, context.CancelFunc, error) {
	if milliseconds == 0 {
		milliseconds = fallback
	}
	// time.Duration is nanoseconds; reject representation overflow rather than
	// imposing a business deadline on long-running operations.
	if milliseconds < 1 || milliseconds > int64((1<<63-1)/time.Millisecond) {
		return nil, nil, errors.New("NATIVE_WAIT_BUDGET_INVALID")
	}
	bounded, cancel := context.WithTimeoutCause(ctx, time.Duration(milliseconds)*time.Millisecond, cause)
	return bounded, cancel, nil
}

// Native reads count toward the poll interval. Slow reads already separate
// samples; only a fast read needs pacing before the next independent sample.
func waitNativePoll(ctx context.Context, started time.Time) error {
	remaining := 100*time.Millisecond - time.Since(started)
	if remaining <= 0 {
		return ctx.Err()
	}
	defer executiontrace.Stage(ctx, "target.poll_wait")()
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Geometry stability needs two distinct host samples. The first ready sample
// seeds the comparison; the next read supplies the final complete frame.
// Condition waits start with a full read for the common already-ready case,
// then poll transient facts while unsatisfied. Collect requests stable pages.
// Required fields select the source before I/O; a failed read never triggers
// another source as a fallback.
// A plain wait also includes reaching the declared App scope. Native read
// failures remain errors; only validated unmet facts or changed captures wait
// under the original deadline.
func (s *nativeScope) waitCapture(ctx context.Context, stable bool, policy nativeReadiness, predicate func(contracts.Observation) (string, bool, error)) (contracts.Observation, error) {
	ctx = executiontrace.Bind(ctx, s.attempt, s.device.DeviceID)
	defer executiontrace.Stage(ctx, "target.readiness")()
	var previousSignature string
	var lastSequence uint64
	var lastFull contracts.Observation
	var requireCompleteFacts bool
	first := true
	for {
		if err := ctx.Err(); err != nil {
			return lastFull, err
		}
		started := time.Now()
		retained := policy.complete || requireCompleteFacts || !stable && first || previousSignature != ""
		first = false
		var frame contracts.Observation
		var err error
		if retained {
			frame, err = s.read(ctx, policy.capture)
		} else {
			frame, err = s.readFacts(ctx, false, policy.candidateCapture())
		}
		if err != nil {
			if stable && err == errNativeFrameIdentityChanged {
				return contracts.Observation{}, err
			}
			// A plain wait includes the declared App becoming foreground.
			// This exact scope rejection has already validated the sample;
			// it cannot satisfy a predicate or become the returned input frame.
			// Stable collection pages retain their stricter App identity scope.
			outsideApp := !stable && err == errNativeAppOutOfScope
			if !outsideApp && !s.resampleCapture(err) {
				return contracts.Observation{}, err
			}
			previousSignature = ""
			lastFull = contracts.Observation{}
		} else {
			if retained {
				lastFull = frame
			}
			resolved := executiontrace.Stage(ctx, "selector.predicate")
			signature, ready, err := predicate(frame)
			resolved()
			if err != nil {
				// A transient candidate projection can contain only the nodes
				// needed to find a path while omitting fields on ancestors or
				// siblings. Repeating that projection cannot turn unknown
				// facts into known ones. For non-retained waits, upgrade the
				// remaining samples to a complete tree under the same owner
				// deadline. Stable collection keeps its strict one-shot
				// contract, and unknown facts still never count as a match.
				if !stable && errors.Is(err, uiselect.ErrFactsUnavailable) {
					requireCompleteFacts = true
					previousSignature = ""
					if waitErr := waitNativePoll(ctx, started); waitErr != nil {
						return lastFull, waitErr
					}
					continue
				}
				return contracts.Observation{}, err
			}
			if err = ctx.Err(); err != nil {
				return lastFull, err
			}
			sequence := s.sequence
			if retained && ready && (!stable || sequence != lastSequence && signature == previousSignature && previousSignature != "") {
				return frame, nil
			} else if sequence != lastSequence {
				previousSignature = ""
				if ready {
					previousSignature = signature
				}
			}
			lastSequence = sequence
		}
		if err := waitNativePoll(ctx, started); err != nil {
			return lastFull, err
		}
	}
}

// NativeCondition evaluates one actual capture. Only complete selector
// resolution can prove absence; unavailable native facts remain unknown.
func NativeCondition(observation contracts.Observation, request contracts.NativeWaitRequest) (bool, error) {
	if request.App != "" && observation.AppContext != request.App {
		return false, nil
	}
	if request.Condition == "keyboardVisible" {
		expected, ok := request.Expected.(bool)
		if !ok {
			return false, errors.New("UI_KEYBOARD_EXPECTATION_REQUIRED")
		}
		if observation.KeyboardVisible == nil {
			return false, errors.New("KEYBOARD_STATE_UNAVAILABLE")
		}
		return *observation.KeyboardVisible == expected, nil
	}
	matches, err := uiselect.CompleteResolve(observation, request.Selector)
	if err != nil {
		return false, err
	}
	if len(matches) > 1 {
		return false, errors.New("LOCATOR_AMBIGUOUS")
	}
	if len(matches) == 0 {
		return (request.Condition == "" || request.Condition == "visible") && request.Expected == false, nil
	}
	node := matches[0]
	if request.Condition == "" || request.Condition == "visible" {
		if node.Visible == nil || containsString(node.UnavailableFields, "visible") {
			return false, errors.New("VISIBLE_STATE_UNAVAILABLE")
		}
		return Visible(node) == (request.Expected != false), nil
	}
	switch request.Condition {
	case "text":
		if containsString(node.UnavailableFields, "text") {
			return false, errors.New("TEXT_STATE_UNAVAILABLE")
		}
		expected, ok := request.Expected.(string)
		if !ok {
			return false, errors.New("UI_TEXT_EXPECTATION_REQUIRED")
		}
		return node.Text == expected, nil
	case "checked":
		if node.Checked == nil || containsString(node.UnavailableFields, "checked") {
			return false, errors.New("CHECKED_STATE_UNAVAILABLE")
		}
		expected, ok := request.Expected.(bool)
		if !ok {
			return false, errors.New("UI_CHECKED_EXPECTATION_REQUIRED")
		}
		return *node.Checked == expected, nil
	default:
		return false, errors.New("UNKNOWN_UI_MATCHER")
	}
}
func (a *Authority) WaitNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeWaitRequest) (contracts.NativeWaitResult, error) {
	result := contracts.NativeWaitResult{Status: "unavailable", ObservationRefs: []string{}, EvidenceRefs: []string{}}
	if err := contracts.Validate("NativeWaitRequest", request); err != nil {
		return result, errors.New("NATIVE_WAIT_REQUEST_INVALID")
	}
	queries := []any{}
	if request.Condition != "keyboardVisible" {
		if err := uiselect.ValidatePortable(request.Selector); err != nil {
			return result, err
		}
		queries = append(queries, request.Selector)
	}
	bounded, cancel, err := nativeBudget(ctx, request.TimeoutMs, 10000)
	if err != nil {
		return result, err
	}
	defer cancel()
	scope, err := a.nativeScope(bounded, workspace, hold, attempt)
	if err != nil {
		return result, err
	}
	if err := scope.bindConditionApp(bounded, request.App); err != nil {
		return result, err
	}
	condition := request.Condition
	if condition == "" {
		condition = "visible"
	}
	policy, err := scope.readiness(queries, condition)
	if err != nil {
		return result, err
	}
	// A condition consumes selector dependencies and its requested property,
	// not input stability or hit-point facts. Snapshot queries retain their
	// complete capture plan.
	if !policy.snapshot {
		policy.capture.Fields = append([]string(nil), policy.readFields...)
		policy.fields = append([]string(nil), policy.readFields...)
	}
	policy.capture.Keyboard = condition == "keyboardVisible"
	var pendingConditionErr error
	observation, err := scope.waitCapture(bounded, false, policy, func(obs contracts.Observation) (string, bool, error) {
		matched, err := NativeCondition(obs, request)
		if errors.Is(err, uiselect.ErrFactsUnavailable) {
			pendingConditionErr = err
			return "", false, err
		}
		pendingConditionErr = nil
		return "condition", matched, err
	})
	result.ObservationRefs, result.EvidenceRefs = scope.observations, scope.evidence
	if observation.ObsID != "" {
		result.Observation = &observation
	}
	if err == nil {
		result.Status = "matched"
		return result, nil
	}
	if pendingConditionErr != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		// The selector stayed unknown for the entire wait. Preserve that cause
		// instead of reporting it as established absence or a matching sample.
		result.Code = uiselect.ErrFactsUnavailable.Error()
		return result, pendingConditionErr
	}
	result.Code = nativeFailureCode(err)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		result.Status = "timed_out"
		result.Code = "OBSERVATION_WAIT_TIMEOUT"
	}
	return result, err
}
func nativeFailureCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "NATIVE_OPERATION_CANCELLED"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "NATIVE_OPERATION_TIMEOUT"
	}
	var input *Error
	if errors.As(err, &input) {
		return input.Code
	}
	var observation *observationError
	if errors.As(err, &observation) {
		return observation.code
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return "NATIVE_OPERATION_UNAVAILABLE"
}
