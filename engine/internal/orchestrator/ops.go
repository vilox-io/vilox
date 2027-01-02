package orchestrator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log/slog"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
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

func (o *Orchestrator) Op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any) (any, error) {
	if principal.Kind != "worker" || principal.AttemptID != attemptID {
		return nil, errors.New("FORBIDDEN")
	}
	c, err := o.attemptFor(attemptID)
	if err != nil {
		return nil, err
	}
	c.operations.RLock()
	defer c.operations.RUnlock()
	if err := c.execution.Err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	index, started := c.beginStep()
	// Worker RPCs have their own cancellation context. Reattach the original
	// case deadline to reads without interrupting already dispatched input.
	opCtx := ctx
	switch operation {
	case "capability.call", "observe", "artifact.screenshot", "check.ui", "check.visualHealth", "check.layout", "vision.ground", "agent.check", "wait", "native.read",
		"check.network", "net.observe", "net.request", "net.capture":
		var cancel context.CancelFunc
		if deadline, ok := c.execution.Deadline(); ok {
			opCtx, cancel = context.WithDeadline(ctx, deadline)
		} else {
			opCtx, cancel = context.WithCancel(ctx)
		}
		defer cancel()
		stop := context.AfterFunc(c.execution, cancel)
		defer stop()
	}
	var transfers []rundir.ObservationTransfer
	outcome := o.executeOperation(context.WithValue(opCtx, transferKey{}, &transfers), c, operation, params)
	if operation == "native.action" {
		outcome.NativeAction = getString(params, "action")
	}
	// An act reply already carries its own effect. Preserve write facts for
	// lost replies and interrupted inputs without exposing their payloads.
	if outcome.NativeEffect == "unknown" && outcome.Err != nil {
		var settled inputOutcomeError
		if !errors.As(outcome.Err, &settled) {
			outcome.Err = inputOutcomeError{err: outcome.Err, outcome: map[string]any{
				"effect": "unknown", "sent": outcome.InputSent, "partial": outcome.InputPartial,
			}}
		}
	}
	outcome.Transfers = transfers
	if stepErr := c.recordStep(ctx, index, operation, started, outcome); stepErr != nil {
		outcome.Err = stepErr
	} else if batch, ok := outcome.Value.(contracts.NetworkRequestObservation); ok && operation == "net.observe" && outcome.Err == nil {
		batch.Step = int64(index)
		outcome.Value = batch
		c.mu.Lock()
		if c.networkObservations == nil {
			c.networkObservations = make(map[int64]bool)
		}
		c.networkObservations[batch.Step] = true
		c.mu.Unlock()
	}
	if outcome.Err != nil {
		slog.Debug("attempt operation failed", "runId", c.runID, "caseId", c.casePath, "deviceId", c.device.DeviceID, "operation", operation, "error", outcome.Err)
	}
	return outcome.Value, outcome.Err
}

func (o *Orchestrator) executeOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	if modelOperation(operation) && c.cell.Run().Plan().Kind == "qualify" {
		return stepOutcome{Err: errors.New("CASE_QUALIFY_MODEL_REVIEW_REQUIRED: use a regular run for model operations")}
	}
	switch operation {
	case "net.mock", "net.unmock", "net.replay":
		c.mockMu.Lock()
		defer c.mockMu.Unlock()
	}
	if o.Net != nil {
		if err := o.Net.CheckIOSSimulatorProxy(ctx, c.device); err != nil {
			return stepOutcome{Err: err}
		}
	}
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
		return c.checkValue(params)
	case "check.backend":
		return o.checkBackend(ctx, c, params)
	case "check.network":
		return o.checkNetwork(ctx, c, params)
	case "check.visualHealth":
		return o.checkVisualHealth(ctx, c, params)
	case "check.layout":
		return o.checkLayout(ctx, c, params)
	case "check.web":
		return o.checkWeb(ctx, c, params)
	case "web.targets", "web.bind", "web.inspect":
		return o.webOperation(ctx, c, operation, params)
	case "web.click", "web.fill", "web.scroll":
		return o.webInputOperation(ctx, c, operation, params)
	case "backend":
		return o.backendOperation(ctx, c, params)
	case "agent.check":
		return o.agentCheck(ctx, c, params)
	case "net.flows":
		return o.networkFlows(c, params)
	case "net.observe":
		return o.networkObserve(ctx, c, params)
	case "net.fields":
		return o.networkFields(ctx, c, params)
	case "net.request":
		return o.networkRequest(ctx, c, params)
	case "net.record.start":
		return o.networkRecordStart(ctx, c, params)
	case "net.record.stop":
		return o.networkRecordStop(c, params)
	case "net.mock":
		return o.networkMock(ctx, c, params)
	case "net.unmock":
		return o.networkUnmock(ctx, c, params)
	case "net.replay":
		return o.networkReplay(ctx, c, params)
	case "net.capture":
		return o.networkCapture(ctx, c, params)
	case "net.proxy":
		return o.networkProxy(ctx, c)
	case "net.decode":
		return o.networkDecode(ctx, c, params)
	case "capability.call":
		return o.capabilityCall(ctx, c, params)
	case "plugin.call":
		return o.pluginCall(ctx, c, params)
	case "resource.read":
		return o.resourceRead(ctx, c, params)
	case "native.read":
		return o.nativeReadOperation(ctx, c, params)
	case "artifact.screenshot":
		return o.artifactScreenshot(ctx, c, params)
	case "vision.ground":
		return o.visionGround(ctx, c, params)
	case "artifact.attach":
		return o.artifactAttach(c, params)
	case "fixture.open", "fixture.close":
		return fixtureOperation(operation, params)
	default:
		return stepOutcome{Err: errors.New("UNKNOWN_OPERATION")}
	}
}

func (o *Orchestrator) requireWorkspaceApp(c *cellRun, app string) error {
	allowed := workspaceAppAuthorized(c.workspaceSnapshot(), c.device.Platform, c.device.Kind, c.appID, app)
	current := WorkspaceSnapshot{Applications: c.workspace.Applications, Apps: c.workspace.Apps, AllowedApps: c.workspace.AllowedApps}
	if allowed && workspaceAppAuthorized(current, c.device.Platform, c.device.Kind, c.appID, app) {
		return nil
	}
	return errors.New("APP_NOT_AUTHORIZED")
}

func (o *Orchestrator) requireOperationApp(c *cellRun, app string) error {
	if err := o.requireWorkspaceApp(c, app); err == nil {
		return nil
	}
	if systemDialogPackage(c.device.Platform, app) && systemDialogsAccepted(c.workspace) {
		return nil
	}
	return errors.New("APP_NOT_AUTHORIZED")
}

// WorkspaceAppAuthorized covers direct plugin invocations, which have no
// single cell target. Every package explicitly mapped by the workspace's
// primary or additional applications is in scope, as are auxiliary apps.
func WorkspaceAppAuthorized(workspace contracts.Workspace, platform, kind, app string) bool {
	return workspaceConfigAppAuthorized(WorkspaceSnapshot{
		Applications: workspace.Applications,
		AppID:        workspace.AppID,
		Apps:         workspace.Apps,
		AllowedApps:  workspace.AllowedApps,
	}, platform, kind, app)
}

func (o *Orchestrator) pluginCall(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	pluginID, actionID := getString(params, "pluginId"), getString(params, "action")
	target := pluginID + "/" + actionID
	bindings, err := c.runBindings()
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	values := c.definition.Env
	runtime := extensions.Executor{
		WorkspaceID: c.workspaceID, Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli",
		Env: func(ctx context.Context) (map[string]string, error) { return values, nil },
	}
	bound, found := boundPluginRef(bindings, pluginID)
	if !found {
		return stepOutcome{Target: target, Err: errors.New("PLUGIN_NOT_BOUND")}
	}
	runtime.ExpectedPackageDigest = bound.PackageDigest
	// Verify the frozen package before using its declarations to open endpoints.
	plugin, err := runtime.VerifiedVersion(pluginID, bound.Version)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	for _, action := range plugin.Actions {
		if action.ID != actionID {
			continue
		}
		if err := action.CheckGuard(false); err != nil {
			return stepOutcome{Target: target, Err: err}
		}
		if len(action.DeviceEndpoints) > 0 {
			if err := o.requireWorkspaceApp(c, c.appID); err != nil {
				return stepOutcome{Target: target, Err: err}
			}
		}
		output, err := o.InvokePluginAction(ctx, runtime, plugin, action, object(params, "input"), c.device, c.appID, &bindings)
		return stepOutcome{Target: target, Value: output, Err: err}
	}
	return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_NOT_FOUND")}
}

func copyActionInput(input map[string]any) map[string]any {
	copied := make(map[string]any, len(input))
	for key, value := range input {
		copied[key] = value
	}
	return copied
}

// InvokePluginAction runs after the caller acquires and authorizes its device.
// A case supplies frozen bindings. A direct call prepares the action's
// workspace bindings before entering this method, so both paths share the
// same action validation and host-owned input injection.
func (o *Orchestrator) InvokePluginAction(ctx context.Context, runtime extensions.Executor,
	plugin extensions.Installed, action extensions.Action, supplied map[string]any,
	device contracts.Device, appID string, frozen *contracts.RunBindings) (output any, err error) {
	runtime.Processes = &o.pluginProcesses
	if runtime.ExpectedPackageDigest == "" {
		runtime.ExpectedPackageDigest = plugin.PackageDigest
	}
	input := copyActionInput(supplied)
	if len(action.DeviceEndpoints) > 0 {
		delete(input, "endpoints")
	}
	input, err = o.injectActionResources(ctx, runtime.WorkspaceID, plugin, action, input, frozen)
	if err != nil {
		return nil, err
	}
	if action.DeclaresDevice() {
		input["device"] = map[string]any{
			"deviceId": device.DeviceID, "platform": device.Platform,
			"kind": device.Kind, "appId": appID,
		}
	}
	if err := extensions.ValidateActionValue(action.Input, input, "PLUGIN_ACTION_INPUT_INVALID"); err != nil {
		return nil, err
	}
	if len(action.DeviceEndpoints) > 0 {
		lease, injected, openErr := o.Endpoints.Open(ctx, device, action.DeviceEndpoints)
		if openErr != nil {
			return nil, openErr
		}
		defer func() { err = errors.Join(err, lease.Close()) }()
		for key, value := range injected {
			input[key] = value
		}
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	_, output, err = runtime.RunCommand(ctx, plugin.ID, plugin.Version, action.Command, payload)
	if err != nil {
		return output, err
	}
	if err := extensions.ValidateActionValue(action.Output, output, "PLUGIN_ACTION_OUTPUT_INVALID"); err != nil {
		return nil, err
	}
	return output, nil
}

// resourceRead serves one versioned data resource file to the case runtime.
// The revision is the one the run bindings froze at run start, so a replayed
// run reads the same bytes it originally executed against regardless of the
// workspace's current mount. The body crosses the RPC boundary base64-encoded
// because resource content is arbitrary bytes, not text.
func (o *Orchestrator) resourceRead(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	input := getString(params, "input")
	path := getString(params, "path")
	target := input + "/" + path
	if input == "" || path == "" {
		return stepOutcome{Target: target, Err: errors.New("RESOURCE_READ_INPUT_REQUIRED")}
	}
	access := o.lockedResources()
	if access == nil {
		return stepOutcome{Target: target, Err: errors.New("RESOURCE_MANAGER_UNAVAILABLE")}
	}
	bindings, err := c.runBindings()
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	var binding contracts.ResourceBinding
	bound := false
	for _, candidate := range bindings.Resources {
		if candidate.Input == input {
			binding = candidate
			bound = true
			break
		}
	}
	if !bound {
		return stepOutcome{Target: target, Err: fmt.Errorf("RESOURCE_READ_NOT_BOUND: %s", input)}
	}
	if binding.ResolvedRevision == "" {
		return stepOutcome{Target: target, Err: fmt.Errorf("RESOURCE_READ_REVISION_UNRESOLVED: %s", input)}
	}
	content, err := access.ReadLocked(ctx, c.workspaceID, binding, path)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	return stepOutcome{Target: target, Value: map[string]any{
		"source":   content.Source,
		"revision": content.Revision,
		"path":     content.Path,
		"body":     base64.StdEncoding.EncodeToString([]byte(content.Body)),
	}}
}

// The native execute transport derives its budget from the context. Keep the
// existing short step limit for direct inputs, app commands and DOM work.
func (c *cellRun) inputContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(15 * time.Second)
	if end, ok := c.execution.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	return context.WithDeadline(ctx, deadline)
}

func (o *Orchestrator) inputOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	stepCtx, cancel := c.inputContext(ctx)
	defer cancel()
	target := operationTarget(operation, params)
	wire := map[string]any{"app": c.appID}
	var frame contracts.Observation
	haveFrame := false
	// A bound observationId makes the input capture-local: the target was
	// resolved against one stored frame, and the input is admitted against
	// that exact capture or rejected at once. It never re-observes or waits
	// for a stable target; the device answers a changed or expired capture
	// with a pre-effect rejection.
	bound := getString(params, "observationId") != ""
	var boundFrame contracts.Observation
	if bound {
		observation, err := c.storedObservation(getString(params, "observationId"))
		if err != nil {
			return stepOutcome{Target: target, Err: err}
		}
		boundFrame = observation
	}
	boundSelector := func(raw any) (string, error) {
		selector, ok := raw.(map[string]any)
		if !ok || len(selector) != 1 {
			return "", errors.New("OBSERVED_TARGET_INVALID")
		}
		nodeID, ok := selector["nodeId"].(string)
		if !ok || nodeID == "" {
			return "", errors.New("OBSERVED_TARGET_INVALID")
		}
		resolved, err := uiselect.Resolve(boundFrame, map[string]any{"nodeId": nodeID})
		if err != nil {
			return "", err
		}
		if len(resolved.Nodes) != 1 {
			return "", errors.New("OBSERVED_TARGET_INVALID")
		}
		return nodeID, nil
	}
	switch operation {
	case "tap", "longPress", "doubleTap":
		if raw, exists := params["selector"]; exists && raw != nil {
			if bound {
				nodeID, err := boundSelector(raw)
				if err != nil {
					return stepOutcome{Target: target, Err: err}
				}
				wire["selector"] = map[string]any{"nodeId": nodeID}
			} else {
				nodeID, observation, err := c.resolveStableTarget(stepCtx, raw, remainingTimeout(stepCtx, 15*time.Second))
				if err != nil {
					return stepOutcome{Target: target, Err: err}
				}
				wire["selector"] = map[string]any{"nodeId": nodeID}
				frame, haveFrame = observation, true
			}
		} else {
			wire["x"], wire["y"] = params["x"], params["y"]
		}
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	case "type":
		if bound {
			nodeID, err := boundSelector(params["selector"])
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			wire["selector"] = map[string]any{"nodeId": nodeID}
		} else {
			nodeID, observation, err := c.resolveOne(stepCtx, params["selector"])
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			wire["selector"] = map[string]any{"nodeId": nodeID}
			frame, haveFrame = observation, true
		}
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
			if bound {
				nodeID, err := boundSelector(raw)
				if err != nil {
					return stepOutcome{Target: target, Err: err}
				}
				wire["selector"] = map[string]any{"nodeId": nodeID}
			} else {
				nodeID, observation, err := c.resolveOne(stepCtx, raw)
				if err != nil {
					return stepOutcome{Target: target, Err: err}
				}
				wire["selector"] = map[string]any{"nodeId": nodeID}
				frame, haveFrame = observation, true
			}
		}
		wire["scale"] = params["scale"]
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	}
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	// observationId is control-plane addressing for the engine-side stored
	// frame. The device contract scopes params to device-visible fields, so
	// it must never cross the wire.
	delete(wire, "observationId")
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       inputID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       operation,
		Params:          wire,
		TimeoutMs:       remainingTimeout(stepCtx, 15*time.Second).Milliseconds(),
	}
	// Coordinate input authority is bound to one captured frame on the device.
	// A selector-driven input reuses the frame its node was resolved from;
	// coordinate-driven input needs one fresh capture. Keys carry no frame.
	if operation != "key" {
		if bound {
			frame, haveFrame = boundFrame, true
		}
		if !haveFrame {
			observation, err := c.observeTree(stepCtx)
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			frame = observation
		}
		command.Observation = contracts.NativeCaptureRef{
			CaptureSeq: frame.CaptureSeq,
			AppContext: frame.AppContext,
			Viewport:   frame.Viewport,
			SessionID:  frame.SessionID,
		}
	}
	// Selector inputs carry the target guard the executor admits against:
	// pointer operations compare the full captured fact snapshot, while text
	// entry must tolerate the editor's focus/value changing as a legitimate
	// effect of typing, so its guard is restricted to stable identity facts.
	if wire["selector"] != nil {
		switch operation {
		case "tap", "longPress", "doubleTap", "pinch":
			command.TargetGuard = contracts.NativeTargetGuard{Kind: "snapshot"}
		case "type":
			command.TargetGuard = contracts.NativeTargetGuard{Kind: "selector", Fields: []string{"id", "class", "package"}}
		}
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
	stepCtx, cancel := c.inputContext(ctx)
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
	var observation contracts.NativeCaptureRef
	if operation == "background" {
		raw, observeErr := c.readFrame(stepCtx, contracts.ObserveTree, providers.CaptureOptions{})
		if observeErr != nil {
			return stepOutcome{Err: observeErr}
		}
		if observeErr = providers.ValidateObservation(raw, c.device); observeErr != nil {
			return stepOutcome{Err: observeErr}
		}
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
		observation = contracts.NativeCaptureRef{
			CaptureSeq: raw.CaptureSeq,
			AppContext: raw.AppContext,
			Viewport:   raw.Viewport,
			SessionID:  raw.SessionID,
		}
	}
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       inputID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       operation,
		Params:          wire,
		Observation:     observation,
		TimeoutMs:       remainingTimeout(stepCtx, 15*time.Second).Milliseconds(),
	}
	// A delayed WLAN dialog can hold focus across runs, including a later
	// offline launch. Apply the workspace's declared policy during launch.
	if operation == "launch" && c.acceptsDeclaredDialogs() {
		stopWatch := watchSystemDialogs(stepCtx, c.provider, c.device, true, "runId", c.runID)
		defer stopWatch()
	}
	executeStarted := time.Now()
	outcome := c.executeCommand(stepCtx, command, c.appID)
	if operation == "launch" {
		c.recordLaunchTiming(executeStarted)
	}
	return outcome
}

// nativeActionOperation is the Locator action entry point. It sends one
// NativeActRequest so resolution, injection and verification stay a single
// device round trip. The selector goes straight to the native act, whose own
// readiness, stability and coverage admission inside the same deadline is the
// click contract; the engine does not pre-resolve it a second time.
func (o *Orchestrator) nativeActionOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	operationID := getString(params, "operationId")
	action := getString(params, "action")
	selector, hasSelector := params["selector"]
	if operationID == "" || action == "" || !hasSelector || selector == nil {
		return stepOutcome{Err: errors.New("NATIVE_ACTION_REQUEST_INVALID")}
	}
	app := getString(params, "app")
	if app == "" {
		app = c.appID
	} else if app != c.appID {
		if err := o.requireWorkspaceApp(c, app); err != nil && (!systemDialogPackage(c.device.Platform, app) || !systemDialogsAccepted(c.workspace) ||
			action != "tap" || !selectorUsesDialogPackage(selector, app)) {
			return stepOutcome{Err: errors.New("APP_NOT_AUTHORIZED")}
		}
	}
	wire, err := nativeActAction(action, params)
	if err != nil {
		return stepOutcome{Err: err}
	}
	request := map[string]any{
		"app":     app,
		"target":  map[string]any{"selector": selector},
		"action":  wire,
		"capture": "none",
	}
	if verify, ok := params["verify"]; ok {
		request["verify"] = verify
	}
	if capture, ok := params["capture"]; ok {
		request["capture"] = capture
	}
	return c.executeActCommand(ctx, operationID, params, request)
}

// nativeScrollOperation scrolls the case until the target selector appears.
func (o *Orchestrator) nativeScrollOperation(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	operationID := getString(params, "operationId")
	selector, hasSelector := params["selector"]
	if operationID == "" || !hasSelector || selector == nil {
		return stepOutcome{Err: errors.New("NATIVE_SCROLL_REQUEST_INVALID")}
	}
	app := getString(params, "app")
	if app == "" {
		app = c.appID
	} else if err := o.requireWorkspaceApp(c, app); err != nil {
		return stepOutcome{Err: err}
	}
	direction := getString(params, "direction")
	if direction == "" {
		direction = "up"
	}
	wire := map[string]any{"kind": "scrollUntil", "until": selector, "direction": direction}
	if value, ok := params["maxSwipes"]; ok {
		wire["maxSwipes"] = value
	}
	request := map[string]any{
		"app":     app,
		"action":  wire,
		"capture": "none",
	}
	if container, ok := params["container"]; ok && container != nil {
		request["target"] = map[string]any{"selector": container}
	}
	return c.executeActCommand(ctx, operationID, params, request)
}

func nativeActAction(action string, params map[string]any) (map[string]any, error) {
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
		wire["kind"] = "swipe"
		direction := getString(params, "direction")
		if direction == "" {
			direction = "up"
		}
		wire["direction"] = direction
		if duration, ok := params["durationMs"]; ok {
			wire["durationMs"] = duration
		}
	default:
		return nil, errors.New("UNKNOWN_NATIVE_ACTION")
	}
	return wire, nil
}

// errActTimeout is the action-deadline outcome while no input was dispatched:
// the waiter inside resolveStableTarget reports it wherever the deadline
// expires, and the owning operation turns it into the not_applied outcome.
var errActTimeout = errors.New("TIMEOUT")

// Preserve the failure code and any settlement facts across the worker RPC.
type inputOutcomeError struct {
	err     error
	outcome map[string]any
}

func (e inputOutcomeError) Error() string    { return e.err.Error() }
func (e inputOutcomeError) Unwrap() error    { return e.err }
func (e inputOutcomeError) OutcomeData() any { return e.outcome }

// The device starts a relative timer on receipt. Charge time spent on
// preparation and sequence allocation without cancelling an admitted act's
// reply wait. Compare in milliseconds before any time.Duration conversion.
func (c *cellRun) inputBudget(ctx context.Context, limitMs int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	deadline, bounded := ctx.Deadline()
	expired := context.DeadlineExceeded
	if c.execution != nil {
		if err := c.execution.Err(); err != nil {
			return 0, err
		}
		if end, ok := c.execution.Deadline(); ok && (!bounded || end.Before(deadline)) {
			deadline, bounded, expired = end, true, workersup.ErrWorkerTimedOut
		}
	}
	if bounded {
		remaining := time.Until(deadline).Milliseconds()
		if remaining < 1 {
			return 0, expired
		}
		if limitMs == 0 || remaining < limitMs {
			return remaining, nil
		}
	}
	if limitMs == 0 {
		return (30 * time.Second).Milliseconds(), nil
	}
	return limitMs, nil
}

func (c *cellRun) dispatchNative(ctx context.Context, command contracts.NativeCommand) (contracts.NativeExecutionReply, stepOutcome) {
	budget, err := c.inputBudget(ctx, command.TimeoutMs)
	if err != nil {
		return contracts.NativeExecutionReply{}, stepOutcome{NativeEffect: "not_applied", Err: err}
	}
	command.TimeoutMs = budget
	if command.Operation == "act" {
		command.Params["timeoutMs"] = budget
	}
	reply, err := c.provider.Execute(ctx, c.device, command)
	outcome := stepOutcome{Err: err, InputPartial: reply.Partial}
	if err != nil {
		var transport *providers.TransportError
		var protocol *providers.ProtocolError
		switch {
		case errors.As(err, &transport):
			if !transport.Written {
				outcome.NativeEffect = "not_applied"
				return reply, outcome
			}
		case errors.As(err, &protocol), err.Error() == "NATIVE_EXECUTION_REPLY_INVALID":
			// A malformed reply proves a write, but cannot settle its effect.
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			// The provider already received the command. Only a transport
			// receipt can establish that cancellation preceded the write.
		default:
			return reply, outcome
		}
		outcome.NativeEffect = "unknown"
	} else if reply.Act != nil {
		outcome.NativeEffect = reply.Act.Effect
	} else {
		switch {
		case reply.Status == "rejected" && !reply.Partial:
			outcome.NativeEffect = "not_applied"
		case reply.Partial, reply.Status == "interrupted", nativeCompletionCodeUnsettled(reply.Code):
			outcome.NativeEffect = "unknown"
		case reply.Status == "completed":
			outcome.NativeEffect = "applied"
		}
	}
	// A lost reply after a write can leave the SDK slot occupied even when
	// the Worker exits normally. A partial effect alone cannot prove that.
	if err != nil || nativeSessionStopping(reply.Code) {
		c.abandonedNative.Store(true)
	}
	outcome.InputSent = true
	if outcome.NativeEffect == "unknown" {
		c.unsettledInput.Store(true)
	}
	return reply, outcome
}

func (c *cellRun) executeActCommand(ctx context.Context, operationID string, params, request map[string]any) stepOutcome {
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	request["protocolVersion"] = contracts.NativeProtocolVersion
	request["actionId"] = operationID
	request["sessionId"] = c.device.SessionID
	request["sequence"] = sequence
	timeoutMs, _ := contracts.JSONInteger(params["timeoutMs"])
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       operationID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          request,
		TimeoutMs:       timeoutMs,
	}
	if c.watchCaptureWarning() {
		stopWatch := watchSystemDialogs(ctx, c.provider, c.device, false, "runId", c.runID)
		defer stopWatch()
	}
	reply, outcome := c.dispatchNative(ctx, command)
	if outcome.Err != nil {
		return outcome
	}
	result := map[string]any{
		"operationId":     operationID,
		"observationRefs": []string{},
		"inputRefs":       []string{},
		"evidenceRefs":    []string{},
	}
	outcome.Value = result
	if reply.Act != nil {
		result["act"] = reply.Act
		outcome.NativeTiming = &reply.Act.Timing
		// Keep only geometry returned by the executor. Selectors and input
		// values can contain personal data, and the resolved point alone
		// cannot identify the view that received the event.
		target := reply.Act.Target
		if len(target.Bounds) == 4 && target.MatchCount > 0 {
			target.NodeRef = ""
			outcome.NativeTarget = &target
		}
	}
	status, code := reply.Status, reply.Code
	if interruption := nativeCompletionInterruption(reply); interruption != "" {
		status, code = "interrupted", interruption
	}
	if reply.Act != nil && status != "completed" && reply.Act.Diagnostics.Phase != "" {
		outcome.NativeDiagnostics = &reply.Act.Diagnostics
	}
	switch status {
	case "completed":
		result["status"] = "succeeded"
		return outcome
	case "rejected", "failed":
		if code == "" {
			code = "NATIVE_ACTION_FAILED"
		}
		result["status"] = "failed"
		result["code"] = code
		outcome.Err = inputOutcomeError{err: errors.New(code), outcome: result}
		return outcome
	case "interrupted":
		if code == "" {
			code = "NATIVE_ACTION_INTERRUPTED"
		}
		result["status"] = "interrupted"
		result["code"] = code
		outcome.Err = inputOutcomeError{err: errors.New(code), outcome: result}
		return outcome
	default:
		outcome.Err = errors.New("NATIVE_ACTION_FAILED")
		return outcome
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
	payload, err := json.Marshal(command.Params)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	input := contracts.NativeInput{
		InputID: command.RequestID, OwnerID: c.runID, DeviceID: c.device.DeviceID,
		AttemptID: c.attemptID, Epoch: c.device.Epoch, PayloadHash: digest.Hash(payload),
		Operation: command.Operation, Payload: command.Params, StudioState: "dispatching",
		CreatedAt: store.Now(), Sequence: command.Sequence, SessionID: c.device.SessionID,
	}
	// A delegated force-stop can leave Harmony's UiTest SDK call pending
	// even after the app exits. Use the same HDC receipt as batch cleanup.
	if command.Operation == "terminate" && c.device.Capabilities["terminate"].CertaintyMode == "verified_tool_receipt" {
		if _, err := c.inputBudget(ctx, command.TimeoutMs); err != nil {
			return stepOutcome{Target: target, NativeEffect: "not_applied", Err: err}
		}
		if err := terminateManagedApp(ctx, c.provider, c.device, c.appID); err != nil {
			return stepOutcome{Target: target, Err: err}
		}
		input.Settlement = "settled_ok"
		input.FinishedAt = store.Now()
		input.CertaintyMode = "verified_tool_receipt"
		input.Receipt = contracts.Receipt{
			InputID: input.InputID, PayloadHash: input.PayloadHash, Epoch: input.Epoch,
			SessionID: input.SessionID, Seq: input.Sequence, Source: input.CertaintyMode,
			Outcome: "native_settled_ok", TerminalBasis: "app_manager_terminate_confirmed", At: input.FinishedAt,
		}
		return stepOutcome{Target: target, Value: input}
	}
	reply, outcome := c.dispatchNative(ctx, command)
	outcome.Target = target
	outcome.InputCaptureSeq = command.Observation.CaptureSeq
	if outcome.Err != nil {
		return outcome
	}
	input.FinishedAt = store.Now()
	input.CertaintyMode = "native_rpc"
	input.Execution = reply
	input.Partial = reply.Partial
	switch reply.Status {
	case "completed":
		input.Settlement = "settled_ok"
		if code := nativeCompletionInterruption(reply); code != "" {
			input.Settlement = "interrupted"
			input.Partial = true
			input.ErrorCode = code
		}
	case "rejected":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_REJECTED"
		}
		input.Settlement = "rejected_before_effect"
		if reply.Partial {
			input.Settlement = "interrupted"
		}
		input.ErrorCode = code
	case "failed":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_FAILED"
		}
		input.Settlement = "settled_error"
		input.ErrorCode = code
	case "interrupted":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_INTERRUPTED"
		}
		input.Settlement = "interrupted"
		input.ErrorCode = code
	default:
		input.Settlement = "settled_error"
		input.ErrorCode = "NATIVE_ACTION_FAILED"
	}
	if input.ErrorCode != "" {
		// Keep dispatch and device effect separate on the Worker error path.
		// The full input also contains the caller's payload.
		outcome.Err = inputOutcomeError{
			err: errors.New(input.ErrorCode),
			outcome: map[string]any{
				"settlement": input.Settlement, "effect": outcome.NativeEffect,
				"sent": outcome.InputSent, "partial": input.Partial,
			},
		}
	}
	outcome.InputPartial = input.Partial
	outcome.Value = input
	return outcome
}

// A device may report completed while still flagging an unconfirmed mutation
// or partial dispatch. Only a settled completion may claim settled_ok.
func nativeCompletionInterruption(reply contracts.NativeExecutionReply) string {
	if reply.Status != "completed" {
		return ""
	}
	if nativeCompletionCodeUnsettled(reply.Code) {
		return reply.Code
	}
	if reply.Partial || reply.Act != nil && reply.Act.Effect == "unknown" {
		return "NATIVE_ACTION_INTERRUPTED"
	}
	return ""
}

func nativeSessionStopping(code string) bool {
	return code == "NATIVE_SESSION_STOPPING" || code == "EXECUTION_SESSION_STOPPING"
}

func nativeCompletionCodeUnsettled(code string) bool {
	return nativeSessionStopping(code) || strings.HasSuffix(code, "_UNCONFIRMED") ||
		code == "SDK_COMPLETION_UNAVAILABLE" || code == "EXECUTION_TIMEOUT"
}

func (c *cellRun) nextSequence() (string, error) {
	return c.o.Authority.NextNativeSequence(c.device.DeviceID)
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
func (c *cellRun) resolveOne(ctx context.Context, selector any) (string, contracts.Observation, error) {
	observation, err := c.observeTree(ctx)
	if err != nil {
		return "", observation, err
	}
	resolved, err := uiselect.Resolve(observation, selector)
	if err != nil {
		return "", observation, err
	}
	if !resolved.Complete {
		return "", observation, uiselect.ErrFactsUnavailable
	}
	if len(resolved.Nodes) == 0 {
		return "", observation, errors.New("LOCATOR_UNAVAILABLE")
	}
	if len(resolved.Nodes) > 1 {
		return "", observation, errors.New("LOCATOR_AMBIGUOUS")
	}
	return resolved.Nodes[0].NodeID, observation, nil
}

// resolveStableTarget waits for the target inside the action's own deadline.
// The screen is re-read at the shared observation interval until the selector
// matches exactly one node and two consecutive reads agree on its bounds; a
// real failure (selector invalid, executor gone, facts unavailable, system
// dialog) still ends the wait immediately. Whatever step the deadline expires
// in — reading the screen, transport, or resolution — the outcome is TIMEOUT,
// and no input has been dispatched yet.
func (c *cellRun) resolveStableTarget(ctx context.Context, selector any, timeout time.Duration) (string, contracts.Observation, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	expired := func() bool {
		return errors.Is(ctx.Err(), context.DeadlineExceeded) || !time.Now().Before(deadline)
	}
	wait := func() error {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errActTimeout
			}
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			return nil
		}
	}
	var previous []int64
	for {
		observation, err := c.observeTree(ctx)
		if err != nil {
			if expired() {
				return "", observation, errActTimeout
			}
			if err = providers.SettleObservationConflict(ctx, deadline, err); err == nil {
				continue
			}
			if errors.Is(err, context.DeadlineExceeded) || expired() {
				return "", observation, errActTimeout
			}
			return "", observation, err
		}
		if c.settleSystemDialog(ctx, observation) {
			// A declared popup was just answered on this frame: the screen is
			// no longer what the observation shows, so resolution restarts on
			// a fresh read instead of computing against invalidated geometry.
			continue
		}
		if pkg := systemDialogApp(c.device.Platform, observation); pkg != "" && !selectorUsesDialogPackage(selector, pkg) {
			return "", observation, errors.New("OBSERVATION_SYSTEM_DIALOG")
		}
		resolved, err := uiselect.Resolve(observation, selector)
		if err != nil {
			return "", observation, err
		}
		if !resolved.Complete {
			return "", observation, uiselect.ErrFactsUnavailable
		}
		if len(resolved.Nodes) > 1 {
			return "", observation, errors.New("LOCATOR_AMBIGUOUS")
		}
		if len(resolved.Nodes) == 1 {
			node := resolved.Nodes[0]
			if previous != nil && sameBounds(previous, node.Bounds) {
				return node.NodeID, observation, nil
			}
			previous = node.Bounds
		} else {
			previous = nil
		}
		if expired() {
			return "", observation, errActTimeout
		}
		if err := wait(); err != nil {
			return "", observation, err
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

func (o *Orchestrator) artifactScreenshot(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	selector, ok := params["selector"]
	observation, raw, err := c.observeCombined(ctx)
	if err != nil {
		return stepOutcome{Err: err}
	}
	if !ok {
		if len(raw.Screenshot) == 0 || observation.ScreenshotRef == "" {
			return stepOutcome{Err: errors.New("SCREENSHOT_UNAVAILABLE")}
		}
		full, err := png.Decode(bytes.NewReader(raw.Screenshot))
		if err != nil {
			return stepOutcome{Err: errors.New("SCREENSHOT_UNAVAILABLE")}
		}
		frame := full.Bounds()
		return stepOutcome{Value: map[string]any{
			"evidenceId":    observation.ScreenshotRef,
			"observationId": observation.ObsID,
			"physicalSize":  observation.Viewport["physicalSize"],
			"base64":        base64.StdEncoding.EncodeToString(raw.Screenshot),
			"bounds":        []int{frame.Min.X, frame.Min.Y, frame.Max.X, frame.Max.Y},
		}}
	}
	nodes, err := uiselect.ResolveComplete(observation, selector)
	if err != nil {
		return stepOutcome{Err: err}
	}
	if len(nodes) != 1 {
		return stepOutcome{Err: errors.New("LOCATOR_AMBIGUOUS")}
	}
	if len(raw.Screenshot) == 0 || o.Evidence == nil {
		return stepOutcome{Err: errors.New("SCREENSHOT_UNAVAILABLE")}
	}
	full, err := png.Decode(bytes.NewReader(raw.Screenshot))
	if err != nil {
		return stepOutcome{Err: errors.New("SCREENSHOT_UNAVAILABLE")}
	}
	b := nodes[0].Bounds
	region := image.Rect(int(b[0]), int(b[1]), int(b[2]), int(b[3]))
	if !region.In(full.Bounds()) || region.Empty() {
		return stepOutcome{Err: errors.New("SCREENSHOT_GEOMETRY_CHANGED")}
	}
	crop := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
	draw.Draw(crop, crop.Bounds(), full, region.Min, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, crop); err != nil {
		return stepOutcome{Err: err}
	}
	item, err := c.putEvidence("screenshot", encoded.Bytes())
	if err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{Value: map[string]any{
		"evidenceId": item.EvidenceID,
		"nodeId":     nodes[0].NodeID,
		"base64":     base64.StdEncoding.EncodeToString(encoded.Bytes()),
		"bounds":     nodes[0].Bounds,
	}}
}

// artifactAttach persists one author attachment inside the run directory.
// Text and JSON bodies arrive inline; image attachments reference the
// screenshot evidence the Locator already produced, verified against this
// cell's own evidence reads. The run report keeps the bytes, never the
// transient evidence store.
func (o *Orchestrator) artifactAttach(c *cellRun, params map[string]any) stepOutcome {
	name, contentType := getString(params, "name"), getString(params, "contentType")
	if name == "" || contentType == "" {
		return stepOutcome{Err: errors.New("ATTACHMENT_IDENTITY_REQUIRED")}
	}
	var body []byte
	ref := getString(params, "evidenceId")
	if ref != "" {
		if contentType != "image/png" {
			return stepOutcome{Err: errors.New("ATTACHMENT_CONTENT_UNSUPPORTED")}
		}
		data, _, err := o.Evidence.ReadOwned(context.Background(), ref, c.workspaceID)
		if err != nil {
			return stepOutcome{Err: errors.New("ATTACHMENT_SOURCE_UNAVAILABLE")}
		}
		body = data
	} else {
		if contentType != "text/plain" && contentType != "application/json" {
			return stepOutcome{Err: errors.New("ATTACHMENT_CONTENT_UNSUPPORTED")}
		}
		body = []byte(getString(params, "text"))
	}
	path, err := c.cell.File("attachments/"+name, body)
	if err != nil {
		return stepOutcome{Err: err}
	}
	return stepOutcome{
		Target: name, AttachmentType: contentType,
		Value: map[string]any{"name": name, "evidenceId": ref, "file": path},
	}
}
