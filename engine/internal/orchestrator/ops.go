package orchestrator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
)

func decodeOperationParams(params map[string]any, target any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return contracts.DecodeJSON(raw, target)
}

func getString(p map[string]any, key string) string { s, _ := p[key].(string); return s }

func object(p map[string]any, key string) map[string]any {
	m, _ := p[key].(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

// Op handles one internal attempt.op call from a worker. It is not exposed in
// the CLI or MCP; the worker keeps its fd3/fd4 frame protocol.
func (o *Orchestrator) Op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any) (any, error) {
	if principal.Kind != "worker" || principal.AttemptID != attemptID {
		return nil, errors.New("FORBIDDEN")
	}
	c, err := o.attemptFor(attemptID)
	if err != nil {
		return nil, err
	}
	if c.workspaceID != workspace {
		return nil, errors.New("FORBIDDEN")
	}
	if err := ctx.Err(); err != nil {
		c.markCancelled()
		return nil, err
	}
	if err := o.waitRunStep(ctx, c.runID); err != nil {
		return nil, err
	}
	index := c.beginStep()
	started := time.Now()
	outcome := o.executeOperation(ctx, c, operation, params)
	if stepErr := c.recordStep(ctx, index, operation, started, outcome); stepErr != nil {
		outcome.Err = stepErr
	}
	if outcome.Err != nil {
		slog.Debug("attempt operation failed", "runId", c.runID, "caseId", c.casePath, "deviceId", c.device.DeviceID, "operation", operation, "error", outcome.Err)
	}
	return outcome.Value, outcome.Err
}

func (o *Orchestrator) executeOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	switch operation {
	case "launch", "terminate", "background":
		return o.appOperation(ctx, c, operation, params)
	case "tap", "longPress", "doubleTap", "type", "swipe", "key", "gesture", "drag", "pinch":
		return o.inputOperation(ctx, c, operation, params)
	case "native.action":
		return o.nativeActionOperation(ctx, c, params)
	case "native.scroll":
		return o.nativeScrollOperation(ctx, c, params)
	case "observe":
		return o.observeOperation(ctx, c, params)
	case "resolve":
		return o.resolveSelectors(ctx, c, params)
	case "wait":
		return o.waitOperation(ctx, c, params)
	case "check.ui":
		return o.checkUI(ctx, c, params)
	case "check.value":
		return checkValue(params)
	case "check.network":
		return o.checkNetwork(ctx, c, params)
	case "check.backend":
		return o.checkBackend(ctx, c, params)
	case "check.visual":
		return o.checkVisual(ctx, c, params)
	case "check.web":
		return o.checkWeb(ctx, c, params)
	case "web.targets", "web.bind", "web.inspect":
		return o.webOperation(ctx, c, operation, params)
	case "backend":
		return o.backendOperation(ctx, c, params)
	case "agent.check":
		return o.agentCheck(ctx, c, params)
	case "net.flows":
		return o.networkFlows(c, params)
	case "net.observe":
		return o.networkObserve(c, params)
	case "net.fields":
		return o.networkFields(c, params)
	case "net.request":
		return o.networkRequest(ctx, c, params)
	case "net.mock":
		return o.networkMock(ctx, c, params)
	case "net.unmock":
		return o.networkUnmock(ctx, c, params)
	case "net.capture":
		return o.networkCapture(ctx, c, params)
	case "net.proxy":
		return o.networkProxy(ctx, c)
	case "net.decode":
		return o.networkDecode(ctx, c, params)
	case "native.read":
		return o.nativeReadOperation(ctx, c, params)
	case "artifact.screenshot":
		return o.artifactScreenshot(ctx, c, params)
	case "artifact.attach":
		return stepOutcome{Value: map[string]any{"name": getString(params, "name"), "evidenceId": getString(params, "evidenceId")}}
	case "fixture.open", "fixture.close":
		return fixtureOperation(operation, params)
	case "debug.checkpoint":
		return stepOutcome{Value: map[string]any{"checkpointId": store.ID("step"), "allowed": true, "mode": "continue"}}
	default:
		return stepOutcome{Err: errors.New("UNKNOWN_OPERATION")}
	}
}

func (c *cellRun) markCancelled() {
	c.mu.Lock()
	c.canceled = true
	c.mu.Unlock()
}

// dispatchNative sends one physical action. Selectors are resolved against the
// current tree at click time; waits only require one matching read.
func (o *Orchestrator) inputOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	target := operationTarget(operation, params)
	wire := map[string]any{}
	switch operation {
	case "tap", "longPress", "doubleTap":
		if raw, exists := params["selector"]; exists && raw != nil {
			nodeID, err := c.resolveStableTarget(stepCtx, raw, remainingTimeout(stepCtx, 15*time.Second))
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			wire["nodeId"] = nodeID
		} else {
			wire["x"], wire["y"] = params["x"], params["y"]
		}
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "type":
		nodeID, err := c.resolveOne(stepCtx, params["selector"])
		if err != nil {
			return stepOutcome{Target: target, Err: err}
		}
		wire["nodeId"] = nodeID
		wire["text"] = getString(params, "text")
		if replace, ok := params["replace"].(bool); ok {
			wire["replace"] = replace
		}
	case "key":
		wire["key"] = getString(params, "key")
	case "swipe", "gesture", "drag":
		wire["from"], wire["to"] = params["from"], params["to"]
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "pinch":
		if center, ok := params["center"]; ok {
			wire["center"] = center
		} else if raw, exists := params["selector"]; exists && raw != nil {
			nodeID, err := c.resolveOne(stepCtx, raw)
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			wire["nodeId"] = nodeID
		}
		wire["scale"] = params["scale"]
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       inputID,
		SessionID:       c.device.SessionID,
		Sequence:        fmt.Sprint(c.sequence.Add(1)),
		Operation:       operation,
		Params:          wire,
		TimeoutMs:       15000,
	}
	return c.executeCommand(stepCtx, command, target)
}

func (o *Orchestrator) appOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	if expected := getString(params, "expectedApp"); expected != "" && expected != c.appID {
		return stepOutcome{Err: errors.New("ATTEMPT_APP_MISMATCH")}
	}
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	wire := map[string]any{"app": c.appID}
	if operation != "terminate" {
		if args, ok := params["arguments"].(map[string]any); ok && len(args) > 0 {
			wire["arguments"] = args
		}
		if ability := getString(params, "abilityName"); ability != "" {
			wire["abilityName"] = ability
		}
	}
	if launchType := getString(params, "launchType"); launchType != "" {
		wire["launchType"] = launchType
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       inputID,
		SessionID:       c.device.SessionID,
		Sequence:        fmt.Sprint(c.sequence.Add(1)),
		Operation:       operation,
		Params:          wire,
		TimeoutMs:       15000,
	}
	return c.executeCommand(stepCtx, command, c.appID)
}

// nativeActionOperation is the Locator action entry point. It sends one
// NativeActRequest so resolution, injection and verification stay a single
// device round trip. Pointer actions still re-read the target position before
// the request, as the click contract requires.
func (o *Orchestrator) nativeActionOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	operationID := getString(params, "operationId")
	action := getString(params, "action")
	selector, hasSelector := params["selector"]
	if operationID == "" || action == "" || !hasSelector || selector == nil {
		return stepOutcome{Err: errors.New("NATIVE_ACTION_REQUEST_INVALID")}
	}
	if app := getString(params, "app"); app != "" && app != c.appID {
		return stepOutcome{Err: errors.New("ATTEMPT_APP_MISMATCH")}
	}
	timeout := durationParam(params, 30*time.Second)
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch action {
	case "tap", "longPress", "doubleTap":
		if _, err := c.resolveStableTarget(stepCtx, selector, remainingTimeout(stepCtx, timeout)); err != nil {
			return stepOutcome{Err: err}
		}
	}
	wire, err := nativeActAction(action, selector, params)
	if err != nil {
		return stepOutcome{Err: err}
	}
	sequence := fmt.Sprint(c.sequence.Add(1))
	request := map[string]any{
		"protocolVersion": contracts.NativeProtocolVersion,
		"actionId":        operationID,
		"sessionId":       c.device.SessionID,
		"sequence":        sequence,
		"app":             c.appID,
		"target":          map[string]any{"selector": selector},
		"action":          wire,
		"timeoutMs":       remainingTimeout(stepCtx, timeout).Milliseconds(),
		"capture":         "none",
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       operationID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          request,
		TimeoutMs:       remainingTimeout(stepCtx, timeout).Milliseconds(),
	}
	return c.executeActCommand(stepCtx, command, operationID)
}

// nativeScrollOperation scrolls the case until the target selector appears.
func (o *Orchestrator) nativeScrollOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	operationID := getString(params, "operationId")
	selector, hasSelector := params["selector"]
	if operationID == "" || !hasSelector || selector == nil {
		return stepOutcome{Err: errors.New("NATIVE_SCROLL_REQUEST_INVALID")}
	}
	timeout := durationParam(params, 30*time.Second)
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	direction := getString(params, "direction")
	if direction == "" {
		direction = "up"
	}
	wire := map[string]any{"kind": "scrollUntil", "until": selector, "direction": direction}
	if value, ok := params["maxSwipes"]; ok {
		wire["maxSwipes"] = value
	}
	sequence := fmt.Sprint(c.sequence.Add(1))
	request := map[string]any{
		"protocolVersion": contracts.NativeProtocolVersion,
		"actionId":        operationID,
		"sessionId":       c.device.SessionID,
		"sequence":        sequence,
		"app":             c.appID,
		"action":          wire,
		"timeoutMs":       remainingTimeout(stepCtx, timeout).Milliseconds(),
		"capture":         "none",
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       operationID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          request,
		TimeoutMs:       remainingTimeout(stepCtx, timeout).Milliseconds(),
	}
	return c.executeActCommand(stepCtx, command, operationID)
}

func nativeActAction(action string, selector any, params map[string]any) (map[string]any, error) {
	wire := map[string]any{"kind": action}
	switch action {
	case "tap", "doubleTap":
	case "longPress":
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "type":
		text, ok := params["text"].(string)
		if !ok {
			return nil, errors.New("NATIVE_ACTION_TEXT_REQUIRED")
		}
		wire["text"] = text
		mode := "append"
		if replace, _ := params["replace"].(bool); replace {
			mode = "replace"
		}
		wire["mode"] = mode
	case "setChecked":
		checked, ok := params["checked"].(bool)
		if !ok {
			return nil, errors.New("NATIVE_ACTION_CHECKED_REQUIRED")
		}
		wire["checked"] = checked
	case "drag":
		target, ok := params["targetSelector"]
		if !ok || target == nil {
			return nil, errors.New("NATIVE_ACTION_TARGET_REQUIRED")
		}
		wire["to"] = map[string]any{"selector": target}
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "pinch":
		scale, ok := params["scale"]
		if !ok {
			return nil, errors.New("NATIVE_ACTION_SCALE_REQUIRED")
		}
		wire["scale"] = scale
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "scroll":
		wire["kind"] = "scrollUntil"
		wire["until"] = selector
		direction := getString(params, "direction")
		if direction == "" {
			direction = "up"
		}
		wire["direction"] = direction
	default:
		return nil, errors.New("UNKNOWN_NATIVE_ACTION")
	}
	return wire, nil
}

func (c *cellRun) executeActCommand(ctx context.Context, command contracts.NativeCommand, operationID string) stepOutcome {
	reply, err := c.provider.Execute(ctx, c.device, command)
	if err != nil {
		return stepOutcome{Err: err}
	}
	result := map[string]any{
		"operationId":     operationID,
		"observationRefs": []string{},
		"inputRefs":       []string{},
		"evidenceRefs":    []string{},
	}
	if reply.Act != nil {
		result["act"] = reply.Act
	}
	switch reply.Status {
	case "completed":
		result["status"] = "succeeded"
		return stepOutcome{Value: result}
	case "rejected", "failed":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_FAILED"
		}
		result["status"] = "failed"
		result["code"] = code
		return stepOutcome{Value: result, Err: errors.New(code)}
	case "interrupted":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_INTERRUPTED"
		}
		result["status"] = "interrupted"
		result["code"] = code
		return stepOutcome{Value: result, Err: errors.New(code)}
	default:
		return stepOutcome{Value: result, Err: errors.New("NATIVE_ACTION_FAILED")}
	}
}

func remainingTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			return remaining
		}
		return time.Millisecond
	}
	return fallback
}

func (c *cellRun) executeCommand(ctx context.Context, command contracts.NativeCommand, target string) stepOutcome {
	reply, err := c.provider.Execute(ctx, c.device, command)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	switch reply.Status {
	case "completed":
		return stepOutcome{Target: target, Value: map[string]any{"ok": true, "status": reply.Status}}
	case "rejected":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_REJECTED"
		}
		return stepOutcome{Target: target, Err: errors.New(code)}
	case "interrupted":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_INTERRUPTED"
		}
		return stepOutcome{Target: target, Err: errors.New(code)}
	default:
		return stepOutcome{Target: target, Err: errors.New("NATIVE_ACTION_FAILED")}
	}
}

func operationTarget(operation string, params map[string]any) string {
	if raw, ok := params["selector"]; ok {
		encoded, _ := json.Marshal(raw)
		return string(encoded)
	}
	if x, ok := params["x"]; ok {
		return fmt.Sprintf("%v,%v", x, params["y"])
	}
	if from, ok := params["from"]; ok {
		encoded, _ := json.Marshal(from)
		return string(encoded)
	}
	if text := getString(params, "text"); text != "" {
		return text
	}
	if key := getString(params, "key"); key != "" {
		return key
	}
	return operation
}

// resolveOne resolves exactly one node from a fresh tree, the same frame an
// input will act on. It never resolves against a stale stored observation.
func (c *cellRun) resolveOne(ctx context.Context, selector any) (string, error) {
	observation, err := c.observeTree(ctx)
	if err != nil {
		return "", err
	}
	resolved, err := uiselect.Resolve(observation, selector)
	if err != nil {
		return "", err
	}
	if !resolved.Complete {
		return "", uiselect.ErrFactsUnavailable
	}
	if len(resolved.Nodes) == 0 {
		return "", errors.New("LOCATOR_UNAVAILABLE")
	}
	if len(resolved.Nodes) > 1 {
		return "", errors.New("LOCATOR_AMBIGUOUS")
	}
	return resolved.Nodes[0].NodeID, nil
}

// resolveStableTarget reads the target twice before a pointer action. The
// first read establishes a position; while the same selector reports different
// bounds the read is repeated until two consecutive reads agree or the step
// budget is exhausted. It never waits for the whole screen to stop changing.
func (c *cellRun) resolveStableTarget(ctx context.Context, selector any, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var previous []int64
	for {
		observation, err := c.observeTree(ctx)
		if err != nil {
			return "", err
		}
		resolved, err := uiselect.Resolve(observation, selector)
		if err != nil {
			return "", err
		}
		if !resolved.Complete {
			return "", uiselect.ErrFactsUnavailable
		}
		if len(resolved.Nodes) == 0 {
			return "", errors.New("LOCATOR_UNAVAILABLE")
		}
		if len(resolved.Nodes) > 1 {
			return "", errors.New("LOCATOR_AMBIGUOUS")
		}
		node := resolved.Nodes[0]
		if previous != nil && sameBounds(previous, node.Bounds) {
			return node.NodeID, nil
		}
		previous = node.Bounds
		if time.Now().After(deadline) {
			return "", errors.New("LOCATOR_UNSTABLE")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func sameBounds(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func fixtureOperation(operation string, params map[string]any) stepOutcome {
	name := getString(params, "name")
	if name == "" {
		return stepOutcome{Err: errors.New("FIXTURE_NAME_REQUIRED")}
	}
	if operation == "fixture.close" {
		status := getString(params, "status")
		if status != "ok" && status != "failed" {
			return stepOutcome{Err: errors.New("INVALID_FIXTURE_STATUS")}
		}
		return stepOutcome{Value: map[string]any{"name": name, "status": status}}
	}
	return stepOutcome{Value: map[string]any{"name": name, "status": "ok"}}
}

// normalizeObservation converts one provider read to the worker-facing shape.
func normalizeObservation(c *cellRun, raw providers.RawObservation) contracts.Observation {
	return contracts.Observation{
		Origin:           contracts.ObservationOrigin{HoldID: "", ConnectionHash: ""},
		ObsID:            store.ID("obs"),
		CaptureSeq:       raw.CaptureSeq,
		DeviceID:         c.device.DeviceID,
		Epoch:            c.device.Epoch,
		AppContext:       raw.AppContext,
		Viewport:         raw.Viewport,
		StudioStart:      time.Now().UTC().Format(time.RFC3339Nano),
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

func (o *Orchestrator) artifactScreenshot(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	selector, ok := params["selector"]
	if !ok {
		return stepOutcome{Err: errors.New("ARTIFACT_SELECTOR_REQUIRED")}
	}
	observation, raw, err := c.observeCombined(ctx)
	if err != nil {
		return stepOutcome{Err: err}
	}
	nodes, err := resolveCapturedSelector(observation, selector)
	if err != nil {
		return stepOutcome{Err: err}
	}
	if len(nodes) != 1 {
		return stepOutcome{Err: errors.New("LOCATOR_AMBIGUOUS")}
	}
	if len(raw.Screenshot) == 0 || o.Evidence == nil {
		return stepOutcome{Err: errors.New("SCREENSHOT_UNAVAILABLE")}
	}
	item, err := c.putEvidence("screenshot", raw.Screenshot)
	if err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{Value: map[string]any{
		"evidenceId": item.EvidenceID,
		"nodeId":     nodes[0].NodeID,
		"base64":     base64.StdEncoding.EncodeToString(raw.Screenshot),
		"bounds":     nodes[0].Bounds,
	}}
}
