package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
	"github.com/vilox-io/vilox/engine/internal/store"
)

type transferKey struct{}

func (c *cellRun) readFrame(ctx context.Context, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	started := time.Now()
	raw, err := c.provider.Observe(ctx, c.device, projection, options)
	c.recordObservationTiming(projection, started)
	if raw.ResponseStage != "" {
		if transfers, ok := ctx.Value(transferKey{}).(*[]rundir.ObservationTransfer); ok {
			transfer := rundir.ObservationTransfer{
				Stage: raw.ResponseStage, WaitMs: raw.ResponseWaitMs, ReadMs: raw.ResponseReadMs,
				ReceivedBytes: raw.ResponseBytes, ExpectedBytes: raw.ResponseLength,
			}
			transfer.TransferID, transfer.DeviceMs = raw.TransferDiagnostics()
			if raw.ResponseStage == "complete" || raw.ResponseStage == "decode" {
				transfer.DecodeMs = new(raw.ResponseDecodeMs)
			}
			*transfers = append(*transfers, transfer)
		}
		hasBody := raw.ResponseStage != "headers" && raw.ResponseStage != "headersStalled" &&
			(raw.ResponseStage != "waitExpired" || raw.ResponseLength != 0)
		if c.cell != nil && c.cell.Run() != nil && hasBody {
			c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingResponseRead, raw.ResponseReadMs)
		}
	}
	if err == nil && c.cell != nil && c.cell.Run() != nil {
		run, device := c.cell.Run(), c.device.DeviceID
		if raw.ScreenReadMs != nil {
			run.RecordTiming(device, rundir.TimingScreenRead, *raw.ScreenReadMs)
		}
		if raw.ScreenEncodeMs != nil {
			run.RecordTiming(device, rundir.TimingScreenEncode, *raw.ScreenEncodeMs)
		}
		run.RecordTiming(device, rundir.TimingResponseDecode, raw.ResponseDecodeMs)
	}
	return raw, err
}

func (c *cellRun) observe(ctx context.Context, projection contracts.ObservationProjection, options providers.CaptureOptions) (contracts.Observation, providers.RawObservation, error) {
	started := time.Now()
	raw, err := c.readFrame(ctx, projection, options)
	if err != nil {
		return contracts.Observation{}, providers.RawObservation{}, err
	}
	observation, err := c.recordObservation(raw, started)
	return observation, raw, err
}

func (c *cellRun) recordObservationTiming(projection contracts.ObservationProjection, started time.Time) {
	if c.cell == nil || c.cell.Run() == nil {
		return
	}
	duration := time.Since(started).Milliseconds()
	if projection == contracts.ObserveCombined {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingObservation, duration)
		return
	}
	if contracts.ObservationHasPixels(projection) {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingScreenshot, duration)
	}
	if contracts.ObservationHasTree(projection) {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingTree, duration)
	}
}

func (c *cellRun) recordPrepareTiming(started time.Time) {
	if c.cell != nil && c.cell.Run() != nil {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingPrepare, time.Since(started).Milliseconds())
	}
}

func (c *cellRun) recordLaunchTiming(started time.Time) {
	if c.cell != nil && c.cell.Run() != nil {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingLaunch, time.Since(started).Milliseconds())
	}
}

func (c *cellRun) recordObservation(raw providers.RawObservation, started time.Time) (contracts.Observation, error) {
	if err := providers.ValidateObservation(raw, c.device); err != nil {
		return contracts.Observation{}, err
	}
	observation := normalizeObservation(c, raw, started)
	if len(raw.Screenshot) != 0 {
		item, err := c.putEvidence("screenshot", raw.Screenshot)
		if err != nil {
			return contracts.Observation{}, err
		}
		observation.ScreenshotRef = item.EvidenceID
	}
	if len(raw.Tree) != 0 {
		tree, err := json.Marshal(raw.Tree)
		if err != nil {
			return contracts.Observation{}, err
		}
		item, err := c.putEvidence("tree", tree)
		if err != nil {
			return contracts.Observation{}, err
		}
		observation.TreeRef = item.EvidenceID
	}
	c.mu.Lock()
	c.observations[observation.ObsID] = observation
	c.mu.Unlock()
	c.publishObservation(observation, raw)
	return observation, nil
}

func (c *cellRun) publishObservation(observation contracts.Observation, raw providers.RawObservation) {
	if raw.Tree != nil || len(raw.Screenshot) != 0 {
		c.o.putRunObservation(c.device.DeviceID, authority.RunObservation{
			Screenshot: append([]byte(nil), raw.Screenshot...), Tree: slices.Clone(raw.Tree), AppID: raw.AppContext,
			TreeComplete: raw.TreeComplete, Viewport: raw.Viewport,
			CapturedAt: observation.StudioEnd, ObservationID: observation.ObsID,
			RunID: c.runID, CasePath: c.casePath, CaseID: c.cell.CaseID(),
		})
	}
}

// Internal frames need the same validation and Studio coordinates as public
// observations, but no reusable handle or temporary evidence files.
func (c *cellRun) observeUIFrame(ctx context.Context, options providers.CaptureOptions) (contracts.Observation, providers.RawObservation, error) {
	started := time.Now()
	raw, err := c.readFrame(ctx, contracts.ObserveCombined, options)
	if err == nil {
		err = providers.ValidateObservation(raw, c.device)
	}
	if err != nil {
		return contracts.Observation{}, providers.RawObservation{}, err
	}
	observation := normalizeObservation(c, raw, started)
	c.publishObservation(observation, raw)
	return observation, raw, nil
}

func (c *cellRun) observeTree(ctx context.Context) (contracts.Observation, error) {
	observation, _, err := c.observe(ctx, contracts.ObserveTree, providers.CaptureOptions{})
	return observation, err
}

func (c *cellRun) observeCondition(ctx context.Context, condition string, selector contracts.Selector) (contracts.Observation, error) {
	if observer, ok := c.provider.(interface {
		ObserveCandidate(context.Context, contracts.Device, contracts.Selector) (providers.RawObservation, error)
	}); ok && condition == "visible" {
		started := time.Now()
		raw, err := observer.ObserveCandidate(ctx, c.device, selector)
		c.recordObservationTiming(contracts.ObserveTree, started)
		if err != nil {
			return contracts.Observation{}, err
		}
		return c.recordObservation(raw, started)
	}
	// A wait returns a reusable observation, including keyboard state.
	observation, _, err := c.observe(ctx, contracts.ObserveTree, providers.CaptureOptions{Keyboard: true})
	return observation, err
}

func normalizeObservation(c *cellRun, raw providers.RawObservation, started time.Time) contracts.Observation {
	return contracts.Observation{
		Origin:           contracts.ObservationOrigin{HoldID: "", ConnectionHash: ""},
		ObsID:            store.ID("obs"),
		CaptureSeq:       raw.CaptureSeq,
		DeviceID:         c.device.DeviceID,
		Epoch:            c.device.Epoch,
		AppContext:       raw.AppContext,
		Viewport:         raw.Viewport,
		StudioStart:      started.UTC().Format(time.RFC3339Nano),
		StudioEnd:        time.Now().UTC().Format(time.RFC3339Nano),
		AfterSettled:     true,
		Tree:             raw.Tree,
		TreeStructure:    raw.TreeStructure,
		TreeRef:          "",
		StudioInstanceID: "run",
		InputStateHash:   "",
		KeyboardVisible:  raw.KeyboardVisible,
		TreeComplete:     raw.TreeComplete,
		SessionID:        raw.SessionID,
		Projection:       raw.Projection,
	}
}

func (c *cellRun) observeCombined(ctx context.Context) (contracts.Observation, providers.RawObservation, error) {
	return c.observe(ctx, contracts.ObserveCombined, providers.CaptureOptions{})
}

func (c *cellRun) storedObservation(id string) (contracts.Observation, error) {
	if id == "" {
		return contracts.Observation{}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	observation, ok := c.observations[id]
	if !ok {
		return contracts.Observation{}, errors.New("OBSERVATION_NOT_FOUND")
	}
	return observation, nil
}

func (o *Orchestrator) observeOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	projection := contracts.ObservationProjection(getString(params, "projection"))
	switch projection {
	case contracts.ObserveTree, contracts.ObservePixels, contracts.ObserveCombined:
	default:
		return stepOutcome{Err: errors.New("OBSERVATION_PROJECTION_INVALID")}
	}
	deadline := time.Now().Add(providers.ObserveSettleWindow)
	for {
		observation, _, err := c.observe(ctx, projection, providers.CaptureOptions{Keyboard: contracts.ObservationHasTree(projection)})
		if err != nil {
			if err = providers.SettleObservationConflict(ctx, deadline, err); err == nil {
				continue
			}
			return stepOutcome{Err: err}
		}
		if projection != contracts.ObservePixels && c.settleSystemDialog(ctx, observation) {
			// Answering a declared popup invalidated this frame, so the
			// observation handed to the case is the settled screen that
			// follows the dismissal, never the popup itself.
			continue
		}
		return stepOutcome{Value: observation, Target: string(projection)}
	}
}

func (o *Orchestrator) waitOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	condition := getString(params, "condition")
	if condition == "" {
		condition = "visible"
	}
	expected, err := o.uiExpectation(c, condition, params)
	outcome := stepOutcome{Target: operationTarget("wait", params), Err: err}
	if err != nil {
		return outcome
	}
	return c.pollUI(ctx, params, condition, expected, outcome)
}

func (o *Orchestrator) checkUI(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	matcher := getString(params, "matcher")
	selector := params["selector"]
	expected, err := o.uiExpectation(c, matcher, params)
	target := operationTarget("check.ui", params)
	assertion := rundirAssertion(id, "ui", expected, "")
	if value, ok := expected.(bool); ok {
		assertion.Expected = fmt.Sprintf("%s=%v", matcher, value)
	}
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	if observationID := getString(params, "observationId"); observationID != "" {
		observation, err := c.storedObservation(observationID)
		if err != nil {
			return stepOutcome{Target: target, Assertion: assertion, Err: err}
		}
		matched, known, actual, err := c.uiCondition(observation, matcher, expected, selector, getString(params, "app"))
		outcome := uiAssertionOutcome(c, assertion, target, matched, known, actual, err)
		// Even a rootless combined frame owns its pixels. A later capture
		// would show a different screen alongside the original verdict.
		if observation.ScreenshotRef != "" && observation.Projection == contracts.ObserveCombined {
			outcome.Observation = &observation
		} else if err == nil && known && matched {
			outcome.CheckedUIObservation = &observation
		}
		return outcome
	}
	return c.pollUI(ctx, params, matcher, expected, stepOutcome{Target: target, Assertion: assertion})
}

// A read may finish after its deadline before the timer publishes ctx.Err().
func uiContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

// Count the read itself towards the sampling interval. The caller owns
// any in-flight read; the polling deadline limits starting another one.
func waitObservationPoll(ctx context.Context, start, deadline time.Time) {
	delay := min(100*time.Millisecond-time.Since(start), time.Until(deadline))
	if delay > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
}

// A zero timeout asks for one settled sample under the caller's read budget.
// Positive budgets cover reads, declared dialogs and the polling interval.
func (c *cellRun) pollUI(parent context.Context, params map[string]any, matcher string, expected any, outcome stepOutcome) stepOutcome {
	timeout := durationParam(params, 10*time.Second)
	ctx := parent
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(parent, timeout, providers.ErrObservationWaitDeadline)
		defer cancel()
	}
	selector := params["selector"]
	app := getString(params, "app")
	assertion := outcome.Assertion
	var observed bool
	var lastActual *string
	var lastFrame *providers.RawObservation
	var readErr error
	deadline, _ := ctx.Deadline()
	for uiContextError(ctx) == nil {
		start := time.Now()
		var observation contracts.Observation
		var raw providers.RawObservation
		if assertion == nil {
			observation, readErr = c.observeCondition(ctx, matcher, selector)
		} else {
			observation, raw, readErr = c.observeUIFrame(ctx, providers.CaptureOptions{Keyboard: matcher == "keyboardVisible"})
		}
		if readErr != nil {
			if timeout > 0 && providers.SettleObservationConflict(ctx, deadline, readErr) == nil {
				continue
			}
			break
		}
		matched, known, actual, err := c.uiCondition(observation, matcher, expected, selector, app)
		if uiContextError(ctx) != nil {
			break
		}
		if assertion != nil {
			outcome.RawObservation = &raw
			assertion.Actual = actual
		}
		if err != nil {
			outcome.Err = err
			return outcome
		}
		if known && matched {
			if assertion == nil {
				outcome.Value = observation
			} else {
				outcome.Value = typedCheckResult(c, assertion.ID, "ui", "deterministic", "platform-tree", "pass")
			}
			return outcome
		}
		if c.settleSystemDialog(ctx, observation) {
			// Dismissing a popup invalidates this sample.
			continue
		}
		if uiContextError(ctx) != nil {
			break
		}
		if pkg := systemDialogApp(c.device.Platform, observation); pkg != "" && !selectorUsesDialogPackage(selector, pkg) {
			outcome.Err = errors.New("OBSERVATION_SYSTEM_DIALOG")
			return outcome
		}
		observed = true
		if known {
			// A later sample may be incomplete. Keep the evaluated value
			// and its combined frame together, even when the text is empty.
			lastActual, lastFrame = &actual, outcome.RawObservation
		}
		if timeout == 0 {
			break
		}
		waitObservationPoll(ctx, start, deadline)
	}

	// expect.rejection can consume a condition timeout as proof. Only an
	// evaluated, settled frame can supply that proof. Preserve the provider's
	// original error if the first read failed or its own budget expired.
	parentErr := uiContextError(parent)
	budgetExpired := errors.Is(readErr, providers.ErrObservationWaitDeadline) && uiContextError(ctx) == context.DeadlineExceeded
	outcome.WaitForReadIdle = budgetExpired
	switch {
	case parentErr != nil:
		outcome.Err = parentErr
	case readErr != nil && (!observed || !budgetExpired):
		outcome.Err = readErr
	case !observed:
		outcome.Err = context.DeadlineExceeded
	case assertion == nil && lastActual == nil:
		// An unreadable condition cannot prove the timeout expected by
		// a rejection assertion, even if the poll budget has expired.
		outcome.Err = errors.New("OBSERVATION_WAIT_UNVERIFIED")
	case assertion == nil:
		message := "OBSERVATION_WAIT_TIMEOUT"
		if *lastActual != "" {
			message += ": " + *lastActual
		}
		outcome.Err = errors.New(message)
	default:
		if lastFrame == nil {
			outcome.Unverified = "ASSERTION_UNVERIFIED"
			if assertion.Actual != "" {
				outcome.Unverified += ": " + assertion.Actual
			}
			outcome.Value = typedCheckResult(c, assertion.ID, "ui", "deterministic", "platform-tree", "unverified")
			return outcome
		}
		assertion.Actual, outcome.RawObservation = *lastActual, lastFrame
		message := "element did not satisfy the expectation"
		if assertion.Actual != "" {
			message += ": " + assertion.Actual
		}
		outcome.Err = errors.New("ASSERTION_FAILED: " + message)
	}
	return outcome
}

// nativeReadOperation reads one element fact. It is a tree read, never a
// device RPC; wait=true re-reads until the target and attribute exist.
func (o *Orchestrator) nativeReadOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	var request contracts.NativeReadRequest
	if err := decodeOperationParams(params, &request); err != nil {
		return stepOutcome{Err: err}
	}
	if err := contracts.Validate("NativeReadRequest", params); err != nil {
		return stepOutcome{Err: err}
	}
	waiting := request.Wait && request.Property != "count" && request.Property != "keyboardVisible"
	timeout := 10 * time.Second
	if request.TimeoutMs != nil {
		timeout = time.Duration(*request.TimeoutMs) * time.Millisecond
		waiting = waiting && timeout > 0
	}
	// Non-waiting reads still need a valid frame. Use the observe window to
	// discard an incomplete capture, then read the property from the first valid tree.
	if !waiting {
		timeout = min(timeout, providers.ObserveSettleWindow)
	}
	deadline := time.Now().Add(timeout)
	result := contracts.NativeReadResult{ReadID: store.ID("read"), Property: request.Property, EvidenceRefs: []string{}}
	for {
		start := time.Now()
		observation, _, err := c.observe(ctx, contracts.ObserveTree, providers.CaptureOptions{Keyboard: request.Property == "keyboardVisible"})
		if err != nil {
			if timeout > 0 {
				if err = providers.SettleObservationConflict(ctx, deadline, err); err == nil {
					continue
				}
			}
			return stepOutcome{Err: err}
		}
		if c.settleSystemDialog(ctx, observation) {
			continue
		}
		if pkg := systemDialogApp(c.device.Platform, observation); pkg != "" && !selectorUsesDialogPackage(request.Selector, pkg) {
			return stepOutcome{Err: errors.New("OBSERVATION_SYSTEM_DIALOG")}
		}
		read, err := readObservationProperty(observation, request)
		if err != nil {
			return stepOutcome{Err: err}
		}
		if waiting && !read.Available {
			waitObservationPoll(ctx, start, deadline)
			if err := uiContextError(ctx); err != nil {
				return stepOutcome{Err: err}
			}
			if time.Now().Before(deadline) {
				continue
			}
		}
		read.ReadID = result.ReadID
		return stepOutcome{Value: read, Target: operationTarget("native.read", params)}
	}
}

func readObservationProperty(observation contracts.Observation, request contracts.NativeReadRequest) (contracts.NativeReadResult, error) {
	result := contracts.NativeReadResult{Property: request.Property, EvidenceRefs: []string{}}
	if request.Property == "keyboardVisible" {
		if observation.KeyboardVisible == nil {
			result.Code = "KEYBOARD_STATE_UNAVAILABLE"
			return result, nil
		}
		result.Available, result.Value = true, *observation.KeyboardVisible
		return result, nil
	}
	resolved, err := uiselect.Resolve(observation, request.Selector)
	if err != nil {
		return result, err
	}
	switch {
	case !resolved.Complete:
		result.Code = "SELECTOR_RESOLUTION_UNVERIFIED"
	case request.Property == "count":
		result.Available, result.Value = true, int64(len(resolved.Nodes))
	case len(resolved.Nodes) > 1:
		return result, errors.New("LOCATOR_AMBIGUOUS")
	case len(resolved.Nodes) == 0:
		result.Code = "LOCATOR_NOT_FOUND"
	default:
		value, available := uiselect.Attribute(resolved.Nodes[0], request.Property)
		if !available {
			result.Code = "ATTRIBUTE_UNAVAILABLE"
			break
		}
		result.Available, result.Value = true, value
	}
	return result, nil
}

func uiAssertionOutcome(c *cellRun, assertion *rundir.Assertion, target string, matched, known bool, actual string, err error) stepOutcome {
	if assertion != nil {
		assertion.Actual = actual
	}
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	if !known {
		return stepOutcome{
			Target: target, Assertion: assertion,
			Unverified: "ASSERTION_UNVERIFIED: " + actual,
			Value:      typedCheckResult(c, assertion.ID, "ui", "deterministic", "platform-tree", "unverified"),
		}
	}
	if !matched {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("ASSERTION_FAILED: " + actual)}
	}
	return stepOutcome{Target: target, Assertion: assertion, Value: typedCheckResult(c, assertion.ID, "ui", "deterministic", "platform-tree", "pass")}
}

// typedCheckResult is the single shape assertion operations return to the
// worker. Its sourceStrength names the evidence layer that actually produced
// the verdict. afterUnknownInput is not a static property of the check: it
// records whether an earlier input in this same attempt lost its settlement,
// because every subsequent fact can be affected by that unknown effect.
func typedCheckResult(c *cellRun, id, source, method, strength, status string) contracts.CheckResult {
	return contracts.CheckResult{
		ObligationID:      id,
		Required:          true,
		Source:            source,
		Method:            method,
		SourceStrength:    strength,
		Status:            status,
		AfterUnknownInput: c.unsettledInput.Load(),
	}
}

// Resolve the implicit toBeVisible() expectation once for evaluation and evidence.
func (o *Orchestrator) uiExpectation(c *cellRun, matcher string, params map[string]any) (any, error) {
	expected, supplied := params["expected"]
	if matcher == "visible" {
		// Only check.ui requires a boolean when supplied. The public wait
		// operation also accepts text, historically ignored for visibility.
		_, assertion := params["matcher"]
		_, text := expected.(string)
		if !supplied || text && !assertion {
			expected = true
		} else if _, ok := expected.(bool); !ok {
			return expected, errors.New("UI_VISIBLE_EXPECTATION_REQUIRED")
		}
	}
	if app := getString(params, "app"); app != "" {
		return expected, o.requireOperationApp(c, app)
	}
	return expected, nil
}

// uiCondition evaluates one assertion matcher on one actual tree.
func (c *cellRun) uiCondition(observation contracts.Observation, matcher string, expected any, selector any, app string) (matched, known bool, actual string, err error) {
	// An identical control in a different foreground app says nothing
	// about the primary app selected for this cell.
	implicit := app == ""
	if implicit {
		app = c.appID
	}
	if app != "" && (observation.AppContext == "" || observation.AppContext == "unknown") {
		return false, false, "app context unavailable", nil
	}
	if app != "" && observation.AppContext != app {
		return false, !implicit, "app " + observation.AppContext + " is not " + app, nil
	}
	if matcher == "keyboardVisible" {
		want, ok := expected.(bool)
		if !ok {
			return false, false, "", errors.New("UI_KEYBOARD_EXPECTATION_REQUIRED")
		}
		if observation.KeyboardVisible == nil {
			return false, false, "keyboard state unavailable", nil
		}
		return *observation.KeyboardVisible == want, true, fmt.Sprintf("keyboardVisible=%v", *observation.KeyboardVisible), nil
	}
	if matcher != "text" && matcher != "visible" && matcher != "checked" {
		return false, false, "", errors.New("UNKNOWN_UI_MATCHER")
	}
	resolved, err := uiselect.Resolve(observation, selector)
	if err != nil {
		return false, false, "", err
	}
	if !resolved.Complete {
		return false, false, strings.Join(resolved.UnavailableReasons, ","), nil
	}
	if len(resolved.Nodes) == 0 {
		return matcher == "visible" && expected == false, true, "element absent", nil
	}
	if len(resolved.Nodes) > 1 {
		return false, true, fmt.Sprintf("%d elements matched", len(resolved.Nodes)), nil
	}
	value, available := uiselect.Attribute(resolved.Nodes[0], matcher)
	if matcher == "text" {
		want, ok := expected.(string)
		if !ok {
			return false, false, "", errors.New("UI_TEXT_EXPECTATION_REQUIRED")
		}
		if !available {
			return false, false, "text unavailable", nil
		}
		return value == want, true, value.(string), nil
	}
	if matcher == "visible" {
		if !available {
			return false, false, "visibility unavailable", nil
		}
		return value == expected, true, fmt.Sprintf("visible=%v", value), nil
	}
	want, ok := expected.(bool)
	if !ok {
		return false, false, "", errors.New("UI_CHECKED_EXPECTATION_REQUIRED")
	}
	if !available {
		return false, false, "checked state unavailable", nil
	}
	return value == want, true, fmt.Sprintf("checked=%v", value), nil
}

func rundirAssertion(id, kind string, expected any, actual string) *rundir.Assertion {
	encoded, _ := json.Marshal(expected)
	return &rundir.Assertion{ID: id, Kind: kind, Expected: string(encoded), Actual: actual}
}

func (c *cellRun) checkValue(params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	expected, _ := json.Marshal(params["expected"])
	actual, _ := json.Marshal(params["actual"])
	assertion := &rundir.Assertion{ID: id, Kind: "value", Expected: string(expected), Actual: string(actual)}
	if raw, exists := params["observationSteps"]; exists {
		steps, ok := raw.([]any)
		if !ok || len(steps) == 0 || len(steps) > 256 {
			return stepOutcome{Err: errors.New("OBSERVATION_STEPS_INVALID")}
		}
		c.mu.Lock()
		for _, ref := range steps {
			step, valid := contracts.JSONInteger(ref)
			if !valid || !c.networkObservations[step] {
				c.mu.Unlock()
				return stepOutcome{Err: errors.New("OBSERVATION_STEP_NOT_FOUND")}
			}
			assertion.ObservationSteps = append(assertion.ObservationSteps, step)
		}
		c.mu.Unlock()
	}
	if string(expected) != string(actual) {
		return stepOutcome{Assertion: assertion, Err: fmt.Errorf("ASSERTION_FAILED: expected %s, got %s", expected, actual)}
	}
	if rejectedValue, exists := params["rejectedStep"]; exists {
		rejectedStep, ok := contracts.JSONInteger(rejectedValue)
		if !ok || rejectedStep < 1 {
			return stepOutcome{Assertion: assertion, Err: errors.New("REJECTED_STEP_INVALID")}
		}
		failure, found := c.failure(int(rejectedStep))
		if !found {
			return stepOutcome{Assertion: assertion, Err: errors.New("REJECTED_STEP_NOT_FAILED")}
		}
		var expectedCode string
		if err := json.Unmarshal(expected, &expectedCode); err != nil || !errs.IsCode(expectedCode) {
			return stepOutcome{Assertion: assertion, Err: errors.New("REJECTED_STEP_CODE_REQUIRED")}
		}
		if failure.code != expectedCode {
			return stepOutcome{Assertion: assertion, Err: errors.New("REJECTED_STEP_CODE_MISMATCH")}
		}
		assertion.Kind = "rejection"
		assertion.RejectedStep = int(rejectedStep)
	}
	return stepOutcome{Assertion: assertion, Value: typedCheckResult(c, id, "value", "deterministic", "author-value", "pass")}
}

func durationParam(params map[string]any, fallback time.Duration) time.Duration {
	if value, ok := contracts.JSONInteger(params["timeoutMs"]); ok {
		return time.Duration(value) * time.Millisecond
	}
	return fallback
}
