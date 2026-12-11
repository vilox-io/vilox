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

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/resourceinjection"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func decodeOperationParams(params map[string]any, target any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return contracts.DecodeJSON(raw, target)
}

// actionDeclaresDevice reports whether an action input schema declares a
// top-level device property. The schema is the plugin's own declaration, so
// the case runtime injects the device route exactly where the action reads
// it.
func actionDeclaresDevice(schema json.RawMessage) bool {
	if len(schema) == 0 {
		return false
	}
	var document struct {
		Properties map[string]any `json:"properties"`
	}
	if json.Unmarshal(schema, &document) != nil {
		return false
	}
	_, declared := document.Properties["device"]
	return declared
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
	if err := ctx.Err(); err != nil {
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
	if strings.HasPrefix(operation, "net.") && o.Net != nil {
		if err := o.Net.CheckIOSSimulatorProxy(ctx, c.device); err != nil {
			return stepOutcome{Err: err}
		}
		if !c.caChecked {
			if reason := caNotInstalled(ctx, o.Net, c.device); reason != "" {
				return stepOutcome{Err: errors.New(reason)}
			}
			c.caChecked = true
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
	case "check.visual":
		return o.checkVisual(ctx, c, params)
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
	case "plugin.call":
		return o.pluginCall(ctx, c, params)
	case "resource.read":
		return o.resourceRead(ctx, c, params)
	case "native.read":
		return o.nativeReadOperation(ctx, c, params)
	case "artifact.screenshot":
		return o.artifactScreenshot(ctx, c, params)
	case "artifact.attach":
		return o.artifactAttach(c, params)
	case "fixture.open", "fixture.close":
		return fixtureOperation(operation, params)
	default:
		return stepOutcome{Err: errors.New("UNKNOWN_OPERATION")}
	}
}

func (o *Orchestrator) requireWorkspaceApp(c *cellRun, app string) error {
	if workspaceAppAuthorized(c.workspaceSnapshot(), c.device.Platform, c.device.Kind, app) {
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

func (o *Orchestrator) pluginCall(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	pluginID, actionID := getString(params, "pluginId"), getString(params, "action")
	target := pluginID + "/" + actionID
	bindings, err := rundir.ReadBindings(c.workspace.Root, c.runID)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	manager := extensions.Manager{Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
	values := c.definition.Env
	manager.Env = func(ctx context.Context) (map[string]string, error) {
		return values, nil
	}
	selection, err := manager.WorkspaceSelection(ctx, c.workspaceID)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	bound, found := boundPluginRef(bindings, selection, pluginID)
	if !found {
		return stepOutcome{Target: target, Err: errors.New("PLUGIN_NOT_BOUND")}
	}
	plugins, err := manager.List()
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	for _, plugin := range plugins {
		if plugin.ID != pluginID {
			continue
		}
		if plugin.Problem != "" {
			return stepOutcome{Target: target, Err: errors.New("PLUGIN_PACKAGE_UNAVAILABLE")}
		}
		if !plugin.Enabled {
			return stepOutcome{Target: target, Err: errors.New("PLUGIN_DISABLED")}
		}
		if plugin.Version != bound.Version {
			return stepOutcome{Target: target, Err: fmt.Errorf("PLUGIN_BINDING_VERSION_NOT_ACTIVE: %s requires %s, active %s", pluginID, bound.Version, plugin.Version)}
		}
		for _, action := range plugin.Actions {
			if action.ID != actionID {
				continue
			}
			input := object(params, "input")
			for _, resourceInput := range action.ResourceInputs {
				binding, boundResource := boundResourceInput(bindings, plugin.ID, action.ID, resourceInput.Name)
				if resourceInput.Required && !boundResource {
					return stepOutcome{Target: target, Err: fmt.Errorf("PLUGIN_ACTION_RESOURCE_INPUT_UNBOUND: %s", resourceInput.Name)}
				}
				if boundResource {
					if o.Protocol == nil || o.Protocol.Resources == nil {
						return stepOutcome{Target: target, Err: errors.New("RESOURCE_MANAGER_UNAVAILABLE")}
					}
					injector := resourceinjection.Manager{Resources: o.Protocol.Resources, Plugins: manager}
					input, err = injector.Inject(ctx, c.workspaceID, plugin, bound.Version, action, resourceInput, binding, input)
					if err != nil {
						return stepOutcome{Target: target, Err: err}
					}
				}
			}
			// The device route is runtime context, not caller input: an
			// action that declares the device property receives the case's
			// current device inside the input object before validation. Input
			// schemas are strict, so undeclared actions never see the key.
			if actionDeclaresDevice(action.Input) {
				wired := make(map[string]any, len(input)+1)
				for key, value := range input {
					wired[key] = value
				}
				wired["device"] = map[string]any{
					"deviceId":    c.device.DeviceID,
					"platform":    c.device.Platform,
					"kind":        c.device.Kind,
					"debugTarget": c.device.DebugTarget,
					"appId":       c.appID,
				}
				input = wired
			}
			if len(action.Input) != 0 {
				var document map[string]any
				if err := json.Unmarshal(action.Input, &document); err != nil {
					return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_SCHEMA_INVALID")}
				}
				if err := contracts.ValidateJSONSchema(document, input); err != nil {
					return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_INPUT_INVALID")}
				}
			}
			payload, err := json.Marshal(input)
			if err != nil {
				return stepOutcome{Target: target, Err: err}
			}
			_, output, err := manager.RunCommand(ctx, plugin.ID, bound.Version, action.Command, payload)
			if err != nil {
				return stepOutcome{Target: target, Value: output, Err: err}
			}
			if len(action.Output) != 0 {
				var document map[string]any
				if err := json.Unmarshal(action.Output, &document); err != nil {
					return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_SCHEMA_INVALID")}
				}
				if err := contracts.ValidateJSONSchema(document, output); err != nil {
					return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_OUTPUT_INVALID")}
				}
			}
			return stepOutcome{Target: target, Value: output, Err: err}
		}
	}
	return stepOutcome{Target: target, Err: errors.New("PLUGIN_ACTION_NOT_FOUND")}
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
	if o.Protocol == nil || o.Protocol.Resources == nil {
		return stepOutcome{Target: target, Err: errors.New("RESOURCE_MANAGER_UNAVAILABLE")}
	}
	bindings, err := rundir.ReadBindings(c.workspace.Root, c.runID)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	var revision string
	bound := false
	for _, binding := range bindings.Resources {
		if binding.Input == input {
			revision = binding.ResolvedRevision
			bound = true
			break
		}
	}
	if !bound {
		return stepOutcome{Target: target, Err: fmt.Errorf("RESOURCE_READ_NOT_BOUND: %s", input)}
	}
	if revision == "" {
		return stepOutcome{Target: target, Err: fmt.Errorf("RESOURCE_READ_REVISION_UNRESOLVED: %s", input)}
	}
	content, err := o.Protocol.Resources.Read(ctx, c.workspaceID, input, revision, path)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	return stepOutcome{Target: target, Value: map[string]any{
		"source":     content.Source,
		"revision":   content.Revision,
		"path":       content.Path,
		"bodyBase64": base64.StdEncoding.EncodeToString([]byte(content.Body)),
	}}
}

func (o *Orchestrator) inputOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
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
			command.TargetGuard = contracts.NativeTargetGuard{Kind: "selector", Fields: []string{}}
		}
	}
	return c.executeCommand(stepCtx, command, target)
}

func (o *Orchestrator) appOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if operation == "launch" && len(providers.SystemDialogs(c.device.Platform)) != 0 {
		// A declared system modal — capture's WLAN offline warning above all —
		// owns the focused window while it is up. A launch dispatched beneath it
		// leaves the target window created but unfocused, and on the emulator
		// build the executor's focus confirmation then outlives the execute
		// transport deadline: the client closes the connection and the operation
		// surfaces as NATIVE_TRANSPORT_FAILED. Answer declared popups before
		// dispatch so the launch lands on a screen the target can focus on. The
		// launcher home screen itself is never answered: detection keys on the
		// dialog's own copy, not its package.
		//
		// This pre-dispatch read is not a stable-frame requirement: a launch
		// does not consume the frame, it only needs to know whether a declared
		// modal currently owns the screen. Terminate→launch back-to-back often
		// lands inside the window transition where no focused window exists at
		// all, so a torn frame is digested through the same settle window the
		// other polling loops use instead of failing the launch outright.
		deadline := time.Now().Add(observeSettleWindow)
		answers := 0
		for {
			screen, err := c.observeTree(stepCtx)
			if err != nil {
				if err = settleObservationConflict(stepCtx, deadline, err); err == nil {
					continue
				}
				return stepOutcome{Err: err}
			}
			if answers >= 4 || !c.settleSystemDialog(stepCtx, screen) {
				break
			}
			answers++
		}
	}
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
		raw, observeErr := c.provider.Observe(stepCtx, c.device, contracts.ObserveTree, providers.CaptureOptions{})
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
	return c.executeCommand(stepCtx, command, c.appID)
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
		if workspaceAppAuthorized(c.workspaceSnapshot(), c.device.Platform, c.device.Kind, app) {
			// Authorized business Apps addressable by this workspace need no
			// dialog constraint: the executor applies the act against that App.
		} else if !systemDialogPackage(c.device.Platform, app) || !systemDialogsAccepted(c.workspace) ||
			action != "tap" || !selectorUsesDialogPackage(selector, app) {
			return stepOutcome{Err: errors.New("APP_NOT_AUTHORIZED")}
		}
	}
	timeout := durationParam(params, 30*time.Second)
	wire, err := nativeActAction(action, selector, params)
	if err != nil {
		return stepOutcome{Err: err}
	}
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	request := map[string]any{
		"protocolVersion": contracts.NativeProtocolVersion,
		"actionId":        operationID,
		"sessionId":       c.device.SessionID,
		"sequence":        sequence,
		"app":             app,
		"target":          map[string]any{"selector": selector},
		"action":          wire,
		"timeoutMs":       timeout.Milliseconds(),
		"capture":         "none",
	}
	if verify, ok := params["verify"]; ok {
		request["verify"] = verify
	}
	if capture, ok := params["capture"]; ok {
		request["capture"] = capture
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       operationID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          request,
		TimeoutMs:       timeout.Milliseconds(),
	}
	return c.executeActCommand(ctx, command, operationID)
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
	timeout := durationParam(params, 30*time.Second)
	direction := getString(params, "direction")
	if direction == "" {
		direction = "up"
	}
	wire := map[string]any{"kind": "scrollUntil", "until": selector, "direction": direction}
	if value, ok := params["maxSwipes"]; ok {
		wire["maxSwipes"] = value
	}
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	request := map[string]any{
		"protocolVersion": contracts.NativeProtocolVersion,
		"actionId":        operationID,
		"sessionId":       c.device.SessionID,
		"sequence":        sequence,
		"app":             app,
		"action":          wire,
		"timeoutMs":       timeout.Milliseconds(),
		"capture":         "none",
	}
	if container, ok := params["container"]; ok && container != nil {
		request["target"] = map[string]any{"selector": container}
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       operationID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          request,
		TimeoutMs:       timeout.Milliseconds(),
	}
	return c.executeActCommand(ctx, command, operationID)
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

// errActTimeout is the action-deadline outcome while no input was dispatched:
// the waiter inside resolveStableTarget reports it wherever the deadline
// expires, and the owning operation turns it into the not_applied outcome.
var errActTimeout = errors.New("TIMEOUT")

// actOutcomeError keeps the device-settled action outcome on the error path,
// so the worker still reads the exact failure code and effect from one shape.
type actOutcomeError struct {
	code    string
	outcome map[string]any
}

func (e actOutcomeError) Error() string    { return e.code }
func (e actOutcomeError) OutcomeData() any { return e.outcome }

func (c *cellRun) executeActCommand(ctx context.Context, command contracts.NativeCommand, operationID string) stepOutcome {
	// A declared system modal — capture's WLAN offline warning above all —
	// owns the focused window while it is up, and it can appear at any moment
	// inside an act's timeout: HarmonyOS raises it asynchronously the moment
	// the device's connectivity probe next fails under the freshly written
	// capture proxy. When it lands mid-act, the executor's next sample no
	// longer finds the target App's focused window and the operation burns
	// its remaining timeout resampling a screen the executor can never
	// reach, surfacing as TIMEOUT. Resolve and injection inside the native
	// round trip still own their readiness contract; this watcher answers
	// the popups the platform contract already declares answerable for the
	// whole lifetime of the act. It is bounded by the act's own context, so
	// it can never outlive the step it serves, and a popup that reappears
	// faster than we can answer it is the operator's problem, not a loop
	// the act path should hide.
	if len(providers.SystemDialogs(c.device.Platform)) != 0 {
		watchCtx, stopWatch := context.WithCancel(ctx)
		defer stopWatch()
		go c.answerSystemDialogsDuring(watchCtx)
	}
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
		return stepOutcome{Value: result, Err: actOutcomeError{code: code, outcome: result}}
	case "interrupted":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_INTERRUPTED"
		}
		result["status"] = "interrupted"
		result["code"] = code
		return stepOutcome{Value: result, Err: actOutcomeError{code: code, outcome: result}}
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
		payload, err := json.Marshal(command.Params)
		if err != nil {
			return stepOutcome{Target: target, Err: err}
		}
		return stepOutcome{Target: target, Value: contracts.NativeInput{
			InputID:       command.RequestID,
			OwnerID:       c.runID,
			DeviceID:      c.device.DeviceID,
			AttemptID:     c.attemptID,
			Epoch:         c.device.Epoch,
			PayloadHash:   digest.Hash(payload),
			Operation:     command.Operation,
			Payload:       command.Params,
			StudioState:   "dispatching",
			Settlement:    "settled_ok",
			CreatedAt:     store.Now(),
			CertaintyMode: "native_rpc",
			Sequence:      command.Sequence,
			SessionID:     c.device.SessionID,
			Execution:     reply,
			FinishedAt:    store.Now(),
		}}
	case "rejected":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_REJECTED"
		}
		return stepOutcome{Target: target, Err: errors.New(code)}
	case "failed":
		code := reply.Code
		if code == "" {
			code = "NATIVE_ACTION_FAILED"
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
			if err = settleObservationConflict(ctx, deadline, err); err == nil {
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
