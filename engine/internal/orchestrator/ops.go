package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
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
	ctx = context.WithValue(ctx, authoredStepBoundary{}, true)
	result, err := o.op(ctx, principal, workspace, attemptID, operation, params, nil)
	if err != nil {
		slog.Error("Attempt operation failed", "attemptId", attemptID, "workspaceId", workspace, "operation", operation, "cause", err)
	}
	return result, err
}

func (o *Orchestrator) op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any, authoredRequest map[string]any) (result any, operationErr error) {
	if principal.Kind != "worker" || principal.AttemptID != attemptID || !principal.Has("attempt", workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	leave, err := o.enterAttemptOp(attemptID)
	if err != nil {
		return nil, err
	}
	defer leave()
	ctx, cancelOperation := o.attemptOperationContext(ctx, attemptID)
	defer cancelOperation()
	var a contracts.Attempt
	if _, e := o.Store.Get(ctx, "attempt", attemptID, &a); e != nil {
		return nil, e
	}
	ctx = executiontrace.Bind(ctx, attemptID, a.DeviceID)
	defer executiontrace.Stage(ctx, "attempt."+operation)()
	if a.SealedAt != "" {
		return nil, errors.New("ATTEMPT_SEALED")
	}
	r, e := o.Status(ctx, workspace, a.RunID)
	if e != nil {
		return nil, e
	}
	if a.Lifecycle != "running" {
		return nil, errors.New("ATTEMPT_NOT_RUNNING")
	}
	ctx, step := o.beginAuthoredStep(ctx, workspace, a, operation)
	if step != nil {
		defer func() { o.finishAuthoredStep(ctx, step, result, operationErr) }()
	}
	if r.Kind == "qualification" {
		ctx = model.WithoutInference(ctx)
		if inferenceOperation(operation) {
			return nil, errors.New("MODEL_CALLS_FORBIDDEN")
		}
	}
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return nil, e
	}
	w, e = o.frozenWorkspace(ctx, a, w)
	if e != nil {
		return nil, e
	}
	switch operation {
	case "debug.checkpoint":
		return o.DebugCheckpoint(ctx, workspace, attemptID, params)
	case "agent.resolve":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		var request contracts.AttemptAgentResolveParams
		if err := decodeOperationParams(params, &request); err != nil {
			return nil, err
		}
		return o.ResolveAIAction(ctx, workspace, a, request)
	case "app.sdk.connect", "app.sdk.call":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.appSDKOperation(ctx, w, a, operation, params)
	case "net.decode":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.decodeAttemptFlow(ctx, principal, workspace, a, params)
	case "net.mock", "net.unmock", "net.request", "net.capture", "net.record.start", "net.record.stop", "net.replay", "net.observe":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.networkRuntime(ctx, w, a, operation, params)
	case "net.flows", "net.fields":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.networkFacts(ctx, workspace, a, operation, params)
	case "net.proxy":
		// This route-only endpoint names the frozen App as a managed run client.
		// Run cleanup retires that App process once; it never clears App data.
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.Net.ProxyEndpoint(ctx, workspace, r.NetworkSessions[a.DeviceID], a.DeviceID, a.RunID, a.BindingID)
	case "web.targets", "web.bind", "web.inspect":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.webOperation(ctx, w, a, operation, params)
	case "check.web":
		return o.checkWeb(ctx, w, a, params)
	case "agent.check", "agent.query", "agent.watch", "agent.readText", "agent.locate":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.perceptionOperation(ctx, w, a, operation, params)
	case "resolve":
		return o.resolveSelectors(ctx, workspace, a, params)
	case "agent.targetInput":
		return o.inputVisualTarget(ctx, principal, workspace, a, params)
	case "agent.act":
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		var request contracts.GoalRequest
		if err = contracts.DecodeJSON(encoded, &request); err != nil {
			return nil, err
		}
		return o.runGoal(ctx, workspace, a, request)
	case "launch", "terminate", "background", "tap", "longPress", "doubleTap", "type", "swipe", "key", "gesture", "drag", "pinch", "web.click", "web.fill", "web.scroll":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, &authority.Error{Code: "INPUT_FENCED", NotAdmitted: true}
		}
		actual := make(map[string]any, len(params))
		for k, v := range params {
			actual[k] = v
		}
		id := getString(actual, "inputId")
		delete(actual, "inputId")
		boundObservationID := getString(actual, "observationId")
		delete(actual, "observationId")
		boundAnchorID := getString(actual, "anchorId")
		delete(actual, "anchorId")
		if id == "" {
			return nil, errors.New("INPUT_ID_REQUIRED")
		}
		d, e := o.Authority.Device(ctx, a.DeviceID)
		if e != nil {
			return nil, e
		}
		target := w.Apps[d.Platform]
		if target == "" {
			return nil, errors.New("WORKSPACE_APP_NOT_DECLARED")
		}
		if operation == "launch" || operation == "terminate" {
			// Recording retains its actual App as an assertion. Only the frozen
			// attempt target may enter the native payload below.
			if expected, exists := actual["expectedApp"]; exists && expected != target {
				return nil, &authority.Error{Code: "ATTEMPT_APP_MISMATCH", NotAdmitted: true}
			}
			delete(actual, "expectedApp")
		}
		actual["app"] = target
		if operation == "launch" || operation == "background" {
			def, err := o.attemptExecutionDefinition(ctx, workspace, a)
			if err != nil {
				return nil, err
			}
			apps, _ := def.Config["app"].(map[string]any)
			platformApp, _ := apps[d.Platform].(map[string]any)
			if operation == "launch" {
				args := make(map[string]any)
				for key, value := range object(platformApp, "arguments") {
					args[key] = value
				}
				for key, value := range object(params, "arguments") {
					args[key] = value
				}
				if len(args) > 0 {
					actual["arguments"] = args
				}
			}
			if ability, ok := platformApp["abilityName"].(string); ok {
				actual["abilityName"] = ability
			}
			if launchType, ok := platformApp["launchType"].(string); ok && operation == "background" && d.Platform == "harmony" {
				actual["launchType"] = launchType
			}
		}

		obsID := boundAnchorID
		if authority.RequiresObservation(operation) {
			if boundObservationID != "" {
				// Authority owns the final, atomic input admission check and its
				// not-sent disposition. The explicit capture already retained its
				// evidence; a preliminary read must not replace that input result.
				obsID = boundObservationID
			} else {
				projection := contracts.ObserveCombined
				if operation == "key" || operation == "background" {
					projection = contracts.ObserveTree
				}
				obs, observeErr := o.Authority.Observe(ctx, workspace, a.HoldID, projection, providers.CaptureOptions{Keyboard: true})
				if observeErr != nil {
					return nil, observeErr
				}
				if e = o.addAttemptEvidence(ctx, workspace, a.AttemptID, nonEmptyRefs(obs.TreeRef, obs.ScreenshotRef)); e != nil {
					return nil, e
				}
				obsID = obs.ObsID
			}
		}
		if e := contracts.Validate("input:"+operation, actual); e != nil {
			return nil, e
		}
		var i contracts.NativeInput
		if authoredRequest != nil {
			i, e = o.Authority.InputForRequest(ctx, workspace, a.HoldID, attemptID, id, operation, actual, obsID, authoredRequest)
		} else {
			i, e = o.Authority.Input(ctx, workspace, a.HoldID, attemptID, id, operation, actual, obsID)
		}
		if e == nil && i.Settlement == "settled_ok" && (operation == "web.click" || operation == "web.fill" || operation == "web.scroll") && o.Authority.WebViews != nil {
			ref, readErr := o.Authority.WebViews.EvidenceForInput(ctx, workspace, i.InputID)
			if readErr != nil {
				return i, readErr
			}
			if addErr := o.addAttemptEvidence(ctx, workspace, a.AttemptID, []string{ref}); addErr != nil {
				return i, addErr
			}
		}
		return i, e
	case "observe":
		return o.attemptObservation(ctx, workspace, a, contracts.ObservationProjection(getString(params, "projection")))
	case "native.read":
		var request contracts.NativeReadRequest
		if err := decodeOperationParams(params, &request); err != nil {
			return nil, err
		}
		result, release, err := o.Authority.ReadNative(ctx, workspace, a.HoldID, a.AttemptID, request)
		if release != nil {
			defer release()
		}
		if err != nil {
			return result, err
		}
		if err = o.addAttemptEvidence(ctx, workspace, a.AttemptID, result.EvidenceRefs); err != nil {
			return result, err
		}
		return result, nil
	case "native.action", "native.scroll", "native.collect":
		var outcome contracts.NativeOperationOutcome
		var operationErr error
		// Authored locators target the same frozen App as lifecycle inputs.
		// A transient focused window must not choose a different action owner;
		// the device Act still validates the target App and live control facts.
		defaultApp := ""
		if getString(params, "app") == "" {
			device, err := o.Authority.Device(ctx, a.DeviceID)
			if err != nil {
				return nil, err
			}
			defaultApp = w.Apps[device.Platform]
			if defaultApp == "" {
				return nil, errors.New("WORKSPACE_APP_NOT_DECLARED")
			}
		}
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		switch operation {
		case "native.action":
			var request contracts.NativeActionRequest
			if err = contracts.DecodeJSON(encoded, &request); err != nil {
				return nil, err
			}
			if request.App == "" {
				request.App = defaultApp
			}
			outcome, operationErr = o.Authority.ActionNative(ctx, workspace, a.HoldID, a.AttemptID, request)
		case "native.scroll":
			var request contracts.NativeScrollRequest
			if err = contracts.DecodeJSON(encoded, &request); err != nil {
				return nil, err
			}
			if request.App == "" {
				request.App = defaultApp
			}
			outcome, operationErr = o.Authority.ScrollNative(ctx, workspace, a.HoldID, a.AttemptID, request)
		case "native.collect":
			var request contracts.NativeCollectRequest
			if err = contracts.DecodeJSON(encoded, &request); err != nil {
				return nil, err
			}
			if request.App == "" {
				request.App = defaultApp
			}
			outcome, operationErr = o.Authority.CollectNative(ctx, workspace, a.HoldID, a.AttemptID, request)
		}
		evidenceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		evidenceErr := o.addAttemptEvidence(evidenceCtx, workspace, a.AttemptID, outcome.EvidenceRefs)
		cancel()
		if operationErr != nil {
			return outcome, operationErr
		}
		return outcome, evidenceErr
	case "wait":
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		var request contracts.NativeWaitRequest
		if err = contracts.DecodeJSON(encoded, &request); err != nil {
			return nil, err
		}
		result, waitErr := o.Authority.WaitNative(ctx, workspace, a.HoldID, a.AttemptID, request)
		evidenceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		evidenceErr := o.addAttemptEvidence(evidenceCtx, workspace, a.AttemptID, result.EvidenceRefs)
		cancel()
		if waitErr != nil {
			if result.Status == "timed_out" {
				return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
			}
			return nil, waitErr
		}
		if evidenceErr != nil {
			return nil, evidenceErr
		}
		if result.Observation == nil {
			return nil, errors.New("OBSERVATION_UNAVAILABLE")
		}
		return *result.Observation, nil
	case "check.ui":
		return o.checkUI(ctx, w, a, params)
	case "check.network":
		return o.checkNetwork(ctx, w, a, params)
	case "check.backend":
		return o.checkBackend(ctx, w, a, params)
	case "check.value":
		actual, _ := json.Marshal(params["actual"])
		expected, _ := json.Marshal(params["expected"])
		status := "pass"
		if !bytes.Equal(actual, expected) {
			status = "fail"
		}
		item, releaseEvidence, e := o.Evidence.PutPinned(ctx, workspace, "author_value", evidenceJSON(map[string]any{
			"method": "author-value", "actual": params["actual"], "expected": params["expected"],
		}))
		if e != nil {
			return nil, e
		}
		defer releaseEvidence()
		return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "value", "author-value", status, []string{item.EvidenceID}, "", executedCheckRequest{"check.value", params})
	case "check.visual":
		return o.checkVisual(ctx, w, a, params)
	case "artifact.screenshot":
		return o.artifactScreenshot(ctx, workspace, a, params)
	case "artifact.attach":
		return o.artifactAttach(ctx, workspace, a, params)
	case "backend":
		return o.backend(ctx, w, a, params)
	case "fixture.open":
		name := getString(params, "name")
		if name == "" {
			return nil, errors.New("FIXTURE_NAME_REQUIRED")
		}
		c := contracts.ResourceClosure{ResourceID: attemptID + ":fixture:" + name, Kind: "fixture", OwnerScope: "attempt", OwnerID: attemptID, DeviceID: a.DeviceID, Critical: false, RequiredForVerdict: true, Status: "pending"}
		return c, o.Store.Put(ctx, "closure", c.ResourceID, workspace, c)
	case "fixture.close":
		id := attemptID + ":fixture:" + getString(params, "name")
		var c contracts.ResourceClosure
		if _, e := o.Store.Get(ctx, "closure", id, &c); e != nil {
			return nil, e
		}
		status := getString(params, "status")
		if status != "closed" && status != "unresolved" {
			return nil, errors.New("INVALID_CLOSURE_STATUS")
		}
		c.Status = status
		c.ProofRef = "worker_teardown:" + attemptID
		return c, o.Store.Put(ctx, "closure", id, workspace, c)
	default:
		return nil, errors.New("UNKNOWN_OPERATION")
	}
}

func nonEmptyRefs(values ...string) []string {
	refs := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			refs = append(refs, value)
		}
	}
	return refs
}

func (o *Orchestrator) attemptObservation(ctx context.Context, workspace string, a contracts.Attempt, projection contracts.ObservationProjection) (contracts.Observation, error) {
	return o.captureAttemptObservation(ctx, workspace, a, projection, providers.CaptureOptions{Keyboard: true})
}

func (o *Orchestrator) captureAttemptObservation(ctx context.Context, workspace string, a contracts.Attempt, projection contracts.ObservationProjection, options providers.CaptureOptions) (contracts.Observation, error) {
	observation, err := o.Authority.Observe(ctx, workspace, a.HoldID, projection, options)
	if err != nil {
		return contracts.Observation{}, err
	}
	if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)); err != nil {
		return contracts.Observation{}, err
	}
	return observation, nil
}

func (o *Orchestrator) agentObservation(ctx context.Context, workspace string, a contracts.Attempt, projection contracts.ObservationProjection) (contracts.Observation, error) {
	options := providers.CaptureOptions{Keyboard: true}
	if contracts.ObservationHasTree(projection) {
		// Action enumeration needs native hittability; ordinary observations do
		// not request this extra fact. Unknown clickable values remain unknown.
		options.Fields = []string{"clickable"}
	}
	return o.scopedAttemptObservation(ctx, workspace, a, projection, options)
}

func (o *Orchestrator) scopedAttemptObservation(ctx context.Context, workspace string, a contracts.Attempt, projection contracts.ObservationProjection, options providers.CaptureOptions) (contracts.Observation, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.Observation{}, err
	}
	w, err = o.frozenWorkspace(ctx, a, w)
	if err != nil {
		return contracts.Observation{}, err
	}
	d, err := o.Authority.Device(ctx, a.DeviceID)
	if err != nil {
		return contracts.Observation{}, err
	}
	observation, err := o.captureAttemptObservation(ctx, workspace, a, projection, options)
	if err != nil {
		return contracts.Observation{}, err
	}
	if !observation.AfterSettled {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_UNVERIFIED")
	}
	if observation.AppContext != w.Apps[d.Platform] && !contains(w.AllowedApps[d.Platform], observation.AppContext) {
		return contracts.Observation{}, errors.New("AGENT_APP_CONTEXT_OUT_OF_SCOPE")
	}
	return observation, nil
}

func (o *Orchestrator) boundObservation(ctx context.Context, workspace string, a contracts.Attempt, id string) (contracts.Observation, error) {
	var observation contracts.Observation
	_, err := o.Store.GetInWorkspace(ctx, "observation", id, workspace, &observation)
	if err != nil {
		return contracts.Observation{}, err
	}
	if observation.DeviceID != a.DeviceID || !observation.AfterSettled {
		return contracts.Observation{}, errors.New("STALE_OBSERVATION")
	}
	if err := o.Authority.CurrentObservation(ctx, workspace, a.HoldID, observation); err != nil {
		return contracts.Observation{}, err
	}
	return observation, nil
}

// This disposition can only precede input admission. It carries the changed
// complete observation so the Goal runner can recheck completion and decide
// again without treating the discarded decision as an executed action.
type goalDecisionInvalidated struct {
	Observation contracts.Observation
	Code        string
}

func (e *goalDecisionInvalidated) Error() string { return e.Code }

func sameGoalJSON(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}

// Model latency is not native latency. Revalidate the binding before checking
// fresh completion facts or admitting any action selected from an older frame.
func (o *Orchestrator) refreshGoalObservation(ctx context.Context, workspace string, a contracts.Attempt, original contracts.Observation) (contracts.Observation, error) {
	current, err := o.agentObservation(ctx, workspace, a, original.Projection)
	if err != nil {
		return current, err
	}
	hold, err := o.Authority.Hold(ctx, a.HoldID, workspace)
	if err != nil {
		return current, err
	}
	if hold.OwnerKind != "run" || hold.OwnerID != a.RunID || hold.DeviceID != a.DeviceID || hold.State != "active" {
		return current, errors.New("MODEL_CONTEXT_CHANGED")
	}
	if current.DeviceID != original.DeviceID || current.Epoch != original.Epoch || current.SessionID != original.SessionID || current.StudioInstanceID != original.StudioInstanceID || current.AppContext != original.AppContext || current.InputStateHash != original.InputStateHash || current.Origin != original.Origin || original.Origin.HoldID != a.HoldID || !sameGoalJSON(current.Viewport, original.Viewport) {
		return current, errors.New("MODEL_CONTEXT_CHANGED")
	}
	return current, nil
}

func (o *Orchestrator) refreshGoalTarget(ctx context.Context, workspace string, a contracts.Attempt, original contracts.Observation, operation string, params map[string]any) (contracts.Observation, map[string]any, error) {
	current, err := o.refreshGoalObservation(ctx, workspace, a, original)
	if err != nil {
		return current, nil, err
	}
	return o.rebindGoalTarget(ctx, workspace, original, current, operation, params)
}

func (o *Orchestrator) rebindGoalTarget(ctx context.Context, workspace string, original, current contracts.Observation, operation string, params map[string]any) (contracts.Observation, map[string]any, error) {
	originalState, err := nativeGoalState(original)
	if err != nil {
		return current, nil, err
	}
	currentState, err := nativeGoalState(current)
	if err != nil {
		return current, nil, err
	}
	changedContext := func(code string) error {
		if originalState != "" && currentState != "" && originalState != currentState {
			return &goalDecisionInvalidated{Observation: current, Code: code}
		}
		return errors.New(code)
	}
	actual := make(map[string]any, len(params))
	for key, value := range params {
		actual[key] = value
	}
	// Vision selects fresh grounding, not a target from the decision's tree.
	// executeGoalVision captures current pixels and verifies the grounded
	// region again before input; unrelated AX changes must not block that work.
	if operation == "vision" {
		return current, actual, nil
	}
	// Native node IDs are capture-local. Prove leaf identity and the complete
	// query again; an unchanged leaf does not imply unchanged ancestry/children.
	nodeIdentity := func(node contracts.UINode) contracts.UINode { node.NodeID = ""; node.Children = nil; return node }
	if selector := object(params, "selector"); len(selector) > 0 {
		resolution, resolveErr := uiselect.Resolve(original, selector)
		if resolveErr != nil || !resolution.Complete || len(resolution.Nodes) != 1 || !authority.Visible(resolution.Nodes[0]) || !resolution.Nodes[0].Enabled {
			return current, nil, errors.New("MODEL_TARGET_UNAVAILABLE")
		}
		selected := resolution.Nodes
		matches := []contracts.UINode{}
		var walk func([]contracts.UINode)
		walk = func(nodes []contracts.UINode) {
			for _, node := range nodes {
				if sameGoalJSON(nodeIdentity(node), nodeIdentity(selected[0])) {
					matches = append(matches, node)
				}
				walk(node.Children)
			}
		}
		walk(current.Tree)
		if len(matches) != 1 {
			return current, nil, changedContext("MODEL_TARGET_CHANGED")
		}
		refreshed := selector
		if err := uiselect.ValidatePortable(selector); err != nil {
			// A model may point directly at its capture's node. Compound
			// expressions cannot migrate capture-local references by guessing
			// the meaning of every independently referenced ancestor/child.
			if _, compound := selector["kind"]; compound || getString(selector, "nodeId") == "" {
				return current, nil, errors.New("MODEL_SELECTOR_CAPTURE_REFERENCE_UNSUPPORTED")
			}
			refreshed = make(map[string]any, len(selector))
			for key, value := range selector {
				refreshed[key] = value
			}
			refreshed["nodeId"] = matches[0].NodeID
		}
		freshResolution, freshErr := uiselect.Resolve(current, refreshed)
		if freshErr != nil || !freshResolution.Complete || len(freshResolution.Nodes) != 1 || freshResolution.Nodes[0].NodeID != matches[0].NodeID {
			return current, nil, changedContext("MODEL_TARGET_CHANGED")
		}
		actual["selector"] = refreshed
	} else {
		if contracts.ObservationHasTree(original.Projection) && (originalState == "" || currentState == "") {
			return current, nil, errors.New("MODEL_CONTEXT_CHANGED")
		}
		if originalState != currentState {
			return current, nil, changedContext("MODEL_CONTEXT_CHANGED")
		}
		// A native tree cannot describe Canvas pixels. Coordinates inferred
		// from an older image require identical screenshot content as well.
		if operation == "tap" || operation == "swipe" {
			if err := o.requireSameModelImage(ctx, workspace, original, current); err != nil {
				return current, nil, err
			}
			if operation == "tap" {
				var size []int64
				raw, _ := json.Marshal(current.Viewport["physicalSize"])
				if json.Unmarshal(raw, &size) != nil || len(size) != 2 || size[0] <= 0 || size[1] <= 0 {
					return current, nil, errors.New("MODEL_CONTEXT_CHANGED")
				}
				actual["visualGuard"] = map[string]any{"bounds": []int64{0, 0, size[0], size[1]}}
			}
		}
	}
	switch operation {
	case "tap", "type", "key", "swipe", "scroll", "wait", "vision", "finish", "none":
		return current, actual, nil
	default:
		return current, nil, errors.New("MODEL_ACTION_UNSUPPORTED")
	}
}

func (o *Orchestrator) addAttemptEvidence(ctx context.Context, workspace, attemptID string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	lockRaw, _ := o.attemptLocks.LoadOrStore(attemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	var attempt contracts.Attempt
	revision, err := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt)
	if err != nil {
		return err
	}
	if attempt.SealedAt != "" {
		return errors.New("ATTEMPT_SEALED")
	}
	seen := make(map[string]bool, len(attempt.EvidenceRefs)+len(refs))
	for _, ref := range attempt.EvidenceRefs {
		seen[ref] = true
	}
	before := len(attempt.EvidenceRefs)
	for _, ref := range refs {
		if ref != "" && !seen[ref] {
			attempt.EvidenceRefs = append(attempt.EvidenceRefs, ref)
			seen[ref] = true
		}
	}
	if len(attempt.EvidenceRefs) == before {
		recordStepEvidence(ctx, workspace, attemptID, refs)
		return nil
	}
	err = o.Store.Batch(ctx, []store.Doc{{Kind: "attempt", ID: attemptID, Workspace: workspace, Value: attempt, Expected: &revision}}, "attempt.agent_evidence", attemptID, map[string]any{"refs": refs})
	if err == nil {
		recordStepEvidence(ctx, workspace, attemptID, refs)
	}
	return err
}

func validateAgentEvidenceRefs(decision map[string]any, allowed []string) error {
	set := make(map[string]bool, len(allowed))
	for _, ref := range allowed {
		set[ref] = true
	}
	refs, ok := decision["evidenceRefs"].([]any)
	if !ok {
		return errors.New("MODEL_EVIDENCE_REFS_INVALID")
	}
	for _, raw := range refs {
		ref, ok := raw.(string)
		if !ok || !set[ref] {
			return errors.New("MODEL_EVIDENCE_REF_OUT_OF_SCOPE")
		}
	}
	return nil
}
func numericValue(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		v, err := n.Float64()
		return v, err == nil
	case float64:
		return n, true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}

func durationParam(p map[string]any, defaultMs int) time.Duration {
	n, ok := numericValue(p["timeoutMs"])
	if !ok {
		return time.Duration(defaultMs) * time.Millisecond
	}
	if n < 1 {
		n = 1
	}
	return time.Duration(n) * time.Millisecond
}

// This descriptor lives only for the current Engine-validated author call. The
// executed assertion has one durable owner: the CheckResult written below.
type executedCheckRequest struct {
	operation string
	params    map[string]any
}

func equalAssertionJSON(a, b any) bool {
	normalize := func(value any) []byte {
		raw, err := json.Marshal(value)
		var decoded any
		if err != nil || contracts.DecodeJSON(raw, &decoded) != nil {
			return nil
		}
		raw, _ = json.Marshal(decoded)
		return raw
	}
	x, y := normalize(a), normalize(b)
	return x != nil && y != nil && bytes.Equal(x, y)
}

func captureExecutedAssertion(check contracts.CheckResult, requests ...executedCheckRequest) *contracts.ExecutedCheckAssertion {
	unavailable := func(reason string) *contracts.ExecutedCheckAssertion {
		return &contracts.ExecutedCheckAssertion{State: "unavailable", Reason: reason}
	}
	if len(requests) != 1 || getString(requests[0].params, "obligationId") != check.ObligationID {
		return unavailable("request_unavailable")
	}
	r := requests[0]
	branch, schema, source := "", "", ""
	switch r.operation {
	case "check.ui":
		branch, schema, source = "ui", "AttemptCheckUIParams", "ui"
	case "check.network":
		branch, schema, source = "network", "AttemptCheckNetworkParams", "network"
	case "net.request":
		branch, schema, source = "networkRequest", "AttemptNetRequestParams", "network"
	case "check.backend":
		branch, schema, source = "backend", "AttemptCheckBackendParams", "backend"
	case "check.value":
		branch, schema, source = "value", "AttemptCheckValueParams", "value"
	case "check.visual":
		branch, schema, source = "visual", "AttemptCheckVisualParams", "visual"
	case "check.web":
		branch, schema, source = "web", "AttemptCheckWebParams", "ui"
	case "agent.check":
		branch, schema, source = "agent", "AttemptAgentCheckParams", "visual"
	default:
		return unavailable("request_unavailable")
	}
	if source != check.Source {
		return unavailable("request_unavailable")
	}
	params, authored := map[string]any{}, map[string]any{}
	for key, value := range r.params {
		derived := branch == "visual" && (key == "evidenceId" || key == "hash") || branch == "agent" && key == "evidenceRoles"
		if !derived {
			authored[key] = value
		}
		if key != "obligationId" && key != "actual" {
			params[key] = value
		}
	}
	if branch == "backend" || branch == "value" || branch == "web" || branch == "ui" && getString(params, "matcher") != "visible" {
		if _, present := params["expected"]; !present {
			return unavailable("expectation_missing")
		}
	}
	if contracts.Validate(schema, authored) != nil {
		return unavailable("request_unavailable")
	}
	if branch == "network" || branch == "networkRequest" {
		params["sourceStrength"] = check.SourceStrength
		if check.SourceStrength == "" {
			params["sourceStrength"] = defaultStrength("network")
		}
	}
	value := map[string]any{"state": "available", branch: params}
	var assertion contracts.ExecutedCheckAssertion
	raw, err := json.Marshal(value)
	if err != nil || contracts.Validate("ExecutedCheckAssertion", value) != nil || contracts.DecodeJSON(raw, &assertion) != nil {
		return unavailable("request_unavailable")
	}

	return &assertion
}

func (o *Orchestrator) recordCheck(ctx context.Context, w contracts.Workspace, a contracts.Attempt, id, source, strength, status string, refs []string, message string, request ...executedCheckRequest) (contracts.CheckResult, error) {
	return o.recordCheckMethod(ctx, w, a, id, source, strength, "deterministic", status, refs, message, request...)
}

func (o *Orchestrator) recordCheckMethod(ctx context.Context, w contracts.Workspace, a contracts.Attempt, id, source, strength, method, status string, refs []string, message string, request ...executedCheckRequest) (contracts.CheckResult, error) {
	lockRaw, _ := o.attemptLocks.LoadOrStore(a.AttemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	revision, readErr := o.Store.Get(ctx, "attempt", a.AttemptID, &a)
	if readErr != nil {
		return contracts.CheckResult{}, readErr
	}
	if a.SealedAt != "" {
		return contracts.CheckResult{}, errors.New("ATTEMPT_SEALED")
	}
	index := -1
	for i, c := range a.Checks {
		if c.ObligationID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return contracts.CheckResult{}, errors.New("CHECK_NOT_FROZEN")
	}
	c := a.Checks[index]
	frozen := c
	if c.Status != "not_run" {
		return contracts.CheckResult{}, errors.New("CHECK_ALREADY_RECORDED")
	}
	if c.Source != source {
		return c, errors.New("CHECK_SOURCE_MISMATCH")
	}
	c.Method = method
	if c.SourceStrength != "" && c.SourceStrength != strength && !(source == "network" && c.SourceStrength == "route-only" && strength == "target-app") {
		status = "unverified"
	}
	c.Status = status
	c.SourceStrength = strength
	c.EvidenceRefs = refs
	inputs, e := o.Authority.Inputs(ctx, a.RunID)
	if e != nil {
		return c, e
	}
	for _, i := range inputs {
		if i.AttemptID == a.AttemptID && (i.Settlement == "interrupted" || i.Settlement == "running") {
			c.AfterUnknownInput = true
		}
	}
	_, guard, e := o.workspaceBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	c.Message = message
	c.Assertion = captureExecutedAssertion(frozen, request...)
	if err := contracts.Validate("CheckResult", c); err != nil {
		return contracts.CheckResult{}, errors.New("INVALID_CHECK_RESULT")
	}
	a.Checks[index] = c
	a.EvidenceRefs = append(a.EvidenceRefs, refs...)
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "attempt", ID: a.AttemptID, Workspace: w.WorkspaceID, Value: a, Expected: &revision}}, "attempt.check_recorded", a.AttemptID, map[string]any{"obligationId": id, "status": c.Status}); e != nil {
		return contracts.CheckResult{}, e
	}
	view := c
	e = nil
	if e != nil {
		return contracts.CheckResult{}, e
	}
	raw, e := json.Marshal(view)
	if e == nil {
		e = json.Unmarshal(raw, &c)
	}
	return c, e
}
func (o *Orchestrator) checkUI(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (contracts.CheckResult, error) {
	matcher := getString(p, "matcher")
	if matcher != "text" && matcher != "visible" && matcher != "checked" && matcher != "keyboardVisible" {
		return contracts.CheckResult{}, errors.New("UNKNOWN_UI_MATCHER")
	}
	if matcher == "text" {
		if _, ok := p["expected"].(string); !ok {
			return contracts.CheckResult{}, errors.New("UI_TEXT_EXPECTATION_REQUIRED")
		}
	}
	if matcher == "checked" {
		if _, ok := p["expected"].(bool); !ok {
			return contracts.CheckResult{}, errors.New("UI_CHECKED_EXPECTATION_REQUIRED")
		}
	}
	if matcher == "keyboardVisible" {
		if _, ok := p["expected"].(bool); !ok {
			return contracts.CheckResult{}, errors.New("UI_KEYBOARD_EXPECTATION_REQUIRED")
		}
	}
	request := contracts.NativeWaitRequest{App: getString(p, "app"), Condition: matcher, Expected: p["expected"]}
	if matcher != "keyboardVisible" {
		request.Selector = object(p, "selector")
	}
	observationID := getString(p, "observationId")
	var observation contracts.Observation
	var observeErr error
	var evidenceRefs []string
	var matched bool
	var conditionErr error
	var conditionDeadline bool
	if observationID != "" {
		observation, observeErr = o.boundObservation(ctx, w.WorkspaceID, a, observationID)
		evidenceRefs = nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
	} else {
		if _, explicit := p["timeoutMs"]; explicit || matcher == "keyboardVisible" {
			request.TimeoutMs = durationParam(p, 10000).Milliseconds()
		}
		result, release, readErr := o.Authority.CheckNativeCondition(ctx, w.WorkspaceID, a.HoldID, a.AttemptID, request)
		if release != nil {
			defer release()
		}
		evidenceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		evidenceErr := o.addAttemptEvidence(evidenceCtx, w.WorkspaceID, a.AttemptID, result.EvidenceRefs)
		cancel()
		if evidenceErr != nil {
			return contracts.CheckResult{}, errors.Join(readErr, evidenceErr)
		}
		observation, evidenceRefs, observeErr = result.State, result.EvidenceRefs, readErr
		matched, conditionErr = result.Matched, result.ConditionErr
		if result.Deadline != nil {
			// This sample explains an eventual assertion's failure; it is never
			// installed as a fresh observation or used to authorize an input.
			observation = result.Deadline.LastCompleted
			observeErr, conditionDeadline = nil, true
		}
	}
	if err := ctx.Err(); err != nil {
		return contracts.CheckResult{}, err
	}
	if observeErr != nil {
		return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", evidenceRefs, "observation unavailable: "+authority.ObservationFailureCode(observeErr), executedCheckRequest{"check.ui", p})
	}
	status, message := "fail", "element did not satisfy the expectation"
	if matcher == "keyboardVisible" {
		message = "keyboard visibility did not satisfy the expectation"
	}
	if conditionDeadline {
		message = "expectation was not observed before the assertion deadline"
	}
	device, err := o.Authority.Device(ctx, a.DeviceID)
	if err != nil {
		return contracts.CheckResult{}, err
	}
	if observationID != "" {
		matched, conditionErr = authority.NativeCondition(observation, request)
	}
	switch {
	case conditionErr != nil:
		status, message = "unverified", conditionErr.Error()
	case observation.AppContext != w.Apps[device.Platform] && !contains(w.AllowedApps[device.Platform], observation.AppContext):
		status, message = "unverified", "foreground App is outside the declared workspace scope"
	case !observation.AfterSettled:
		status, message = "unverified", "observation is not a settled observation"
	case matched:
		status, message = "pass", ""
	}
	return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", status, evidenceRefs, message, executedCheckRequest{"check.ui", p})
}

func (o *Orchestrator) checkNetwork(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (contracts.CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return contracts.CheckResult{}, err
	}
	if a.BindingID == "" {
		return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", "route-only", "unverified", []string{}, "network binding not activated", executedCheckRequest{"check.network", p})
	}

	ruleID := getString(p, "rule")
	exists, err := o.Net.RuleExists(ctx, w.WorkspaceID, a.BindingID, ruleID)
	if err != nil {
		return contracts.CheckResult{}, err
	}
	if !exists {
		return contracts.CheckResult{}, errors.New("FROZEN_MOCK_RULE_MISSING")
	}
	expectedStrength := ""
	for _, c := range a.Checks {
		if c.ObligationID == getString(p, "obligationId") {
			expectedStrength = c.SourceStrength
		}
	}
	end := time.Now().Add(durationParam(p, 10000))
	for {
		if err := ctx.Err(); err != nil {
			return contracts.CheckResult{}, err
		}
		flows, e := o.Net.BindingFlows(ctx, w.WorkspaceID, a.BindingID)
		if e != nil {
			return contracts.CheckResult{}, e
		}
		var selected, pending *contracts.Flow
		for i := range flows {
			f := &flows[i]
			if f.BindingID != a.BindingID || f.RuleID != ruleID {
				continue
			}
			if f.Lifecycle == "open" {
				if pending == nil {
					pending = f
				}
				continue
			}
			complete := f.Lifecycle == "closed" && !f.Incomplete
			// An earlier open or weaker match must not hide a complete flow
			// that satisfies this obligation's required source strength.
			if complete && (expectedStrength != "target-app" || f.AppIdentity == "verified") {
				selected = f
				break
			}
			if selected == nil || complete && selected.Incomplete {
				selected = f
			}
		}
		expired := !time.Now().Before(end)
		complete := selected != nil && selected.Lifecycle == "closed" && !selected.Incomplete && (expectedStrength != "target-app" || selected.AppIdentity == "verified")
		if complete || pending == nil || expired {
			if selected == nil {
				selected = pending
			}
			if selected != nil {
				if err := ctx.Err(); err != nil {
					return contracts.CheckResult{}, err
				}
				status, strength := "unverified", "route-only"
				if complete && !expired {
					status = "pass"
				}
				if selected.AppIdentity == "verified" {
					strength = "target-app"
				}
				message := ""
				if selected.Lifecycle == "open" {
					message = "matching flow did not complete within current binding window"
				}
				item, releaseEvidence, e := o.Evidence.PutPinned(ctx, w.WorkspaceID, "network_flow", evidenceJSON(*selected))
				if e != nil {
					return contracts.CheckResult{}, e
				}
				defer releaseEvidence()
				return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", strength, status, networkCheckEvidenceRefs(item.EvidenceID, *selected), message, executedCheckRequest{"check.network", p})
			}
			if expired {
				return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", "route-only", "fail", []string{}, "rule not observed within current binding window", executedCheckRequest{"check.network", p})
			}
		}
		wait := min(100*time.Millisecond, time.Until(end))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return contracts.CheckResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// A flow envelope is a snapshot, not an evidence container. Its exact payload
// dependencies must be explicit check roots so sealing and export verify and
// retain the same bytes that this check observed.
func networkCheckEvidenceRefs(envelope string, flow contracts.Flow) []string {
	refs := []string{envelope}
	seen := map[string]bool{envelope: true}
	dependencies := append([]string{
		flow.ExchangeRef, flow.RequestBodyRef, flow.ResponseBodyRef,
		flow.RequestDecodedBodyRef, flow.ResponseDecodedBodyRef,
		flow.ForwardedRequestBodyRef, flow.DeliveredResponseBodyRef,
	}, flow.StreamEvidenceRefs...)
	for _, id := range dependencies {
		if id != "" && !seen[id] {
			seen[id] = true
			refs = append(refs, id)
		}
	}
	return refs
}
func evidenceJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// The author-facing port returns only the protected result. The private
// exchange is also used by host checks, which compare original values from
// this exact request without exposing them through an op or model tool.
func (o *Orchestrator) backend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (any, error) {
	exchange, err := o.exchangeBackend(ctx, w, a, p, false)
	if err != nil {
		return nil, err
	}
	return exchange.public, nil
}

type backendExchange struct {
	origin string
	public any
	raw    any
	rawRef string
}

// The selected origin is an exact member of the frozen authorization list.
// Requiring a bare origin makes every request path relative to that authority.
func selectBackendOrigin(origins []string, params map[string]any) (string, *url.URL, error) {
	origin, specified := params["origin"]
	if !specified {
		if len(origins) != 1 {
			return "", nil, errors.New("BACKEND_ORIGIN_REQUIRED")
		}
		origin = origins[0]
	}
	selected, ok := origin.(string)
	if !ok || selected == "" {
		return "", nil, errors.New("BACKEND_ORIGIN_INVALID")
	}
	allowed := false
	for _, candidate := range origins {
		if candidate == selected {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", nil, errors.New("BACKEND_ORIGIN_NOT_ALLOWED")
	}
	base, err := url.Parse(selected)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.Opaque != "" || base.Path != "" || base.RawPath != "" || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || base.RawFragment != "" || base.String() != selected {
		return "", nil, errors.New("BACKEND_ORIGIN_INVALID")
	}
	return selected, base, nil
}

func (o *Orchestrator) exchangeBackend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any, captureRaw bool) (exchange *backendExchange, resultErr error) {
	method := getString(p, "method")
	if method != "GET" && method != "POST" && method != "DELETE" && method != "PUT" {
		return nil, errors.New("BACKEND_METHOD_NOT_ALLOWED")
	}
	origin, base, e := selectBackendOrigin(w.BackendOrigins, p)
	if e != nil {
		return nil, e
	}
	rel, e := url.Parse(getString(p, "path"))
	if e != nil || rel.IsAbs() || rel.Host != "" || !strings.HasPrefix(rel.Path, "/") || strings.HasPrefix(rel.Path, "//") {
		return nil, errors.New("BACKEND_PATH_OUT_OF_SCOPE")
	}
	target := base.ResolveReference(rel)
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("BACKEND_SCHEME_NOT_ALLOWED")
	}
	_, guard, e := o.workspaceBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return nil, e
	}
	body := p["body"]
	bytesBody, e := json.Marshal(body)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(bytesBody))
	if e != nil {
		return nil, e
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	// Remote effect certainty and a local request producer are distinct facts.
	// A lost mutation response keeps the fixture/attempt unresolved after the
	// original local request scope has closed; it cannot be retried blindly.
	resource := contracts.ResourceClosure{ResourceID: store.ID("backend"), Kind: "backend_effect", OwnerScope: "attempt", OwnerID: a.AttemptID, DeviceID: a.DeviceID, RequiredForVerdict: true, Status: "pending"}
	producer := resource
	producer.ResourceID += ":transport"
	producer.Kind = "backend_transport"
	producer.Critical = true
	result := resource
	result.ResourceID += ":result"
	result.Kind = "backend_result"
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "closure", ID: resource.ResourceID, Workspace: w.WorkspaceID, Value: resource}, {Kind: "closure", ID: producer.ResourceID, Workspace: w.WorkspaceID, Value: producer}, {Kind: "closure", ID: result.ResourceID, Workspace: w.WorkspaceID, Value: result}}, "backend.planned", resource.ResourceID, nil); e != nil {
		return nil, e
	}
	withhold := func(cause error) (*backendExchange, error) {
		// This records local disclosure failure, not a new assertion about the
		// already-dispatched business effect. Neither fact authorizes a replay.
		result.Status = "unresolved"
		result.Reason = "author response was not completed to the author"
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := o.Store.Put(persist, "closure", result.ResourceID, w.WorkspaceID, result); err != nil {
			return nil, err
		}
		return nil, cause
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer func() {
		transport.CloseIdleConnections()
		if closeErr := o.retireExecutionResource(context.Background(), w.WorkspaceID, producer, nil); closeErr != nil {
			exchange = nil
			resultErr = closeErr
		}
	}()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		resource.Status = "unresolved"
		resource.Reason = "unknown_effect"
		if writeErr := o.Store.Put(context.Background(), "closure", resource.ResourceID, w.WorkspaceID, resource); writeErr != nil {
			return nil, writeErr
		}
		return withhold(errors.New("BACKEND_UNKNOWN_EFFECT"))
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if e != nil || len(b) > 2<<20 {
		resource.Status = "unresolved"
		resource.Reason = "response_incomplete"
		if writeErr := o.Store.Put(context.Background(), "closure", resource.ResourceID, w.WorkspaceID, resource); writeErr != nil {
			return nil, writeErr
		}
		return withhold(errors.New("BACKEND_RESPONSE_INCOMPLETE"))
	}
	resource.Status = "closed"
	resource.ProofRef = "http-response:" + workersup.Hash(b)
	if e = o.Store.Put(ctx, "closure", resource.ResourceID, w.WorkspaceID, resource); e != nil {
		return nil, e
	}
	_, guard, e = o.workspaceBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	receipt := map[string]any{"method": method, "origin": origin, "path": rel.String(), "requestHash": workersup.Hash(bytesBody), "responseHash": workersup.Hash(b), "status": resp.StatusCode}
	if e = o.Store.Batch(ctx, []store.Doc{guard}, "backend.receipt", a.AttemptID, receipt); e != nil {
		return withhold(e)
	}
	var responseErr error
	var rawValue any
	if resp.StatusCode >= 400 {
		responseErr = fmt.Errorf("BACKEND_HTTP_%d", resp.StatusCode)
	} else if len(b) == 0 {
		rawValue = map[string]any{}
	} else if contracts.DecodeJSON(b, &rawValue) != nil {
		responseErr = errors.New("BACKEND_INVALID_JSON")
	}
	rawRef := ""
	if captureRaw && responseErr == nil {
		item, releaseEvidence, err := o.Evidence.PutPinned(ctx, w.WorkspaceID, "response_body", b)
		if err != nil {
			return withhold(err)
		}
		defer releaseEvidence()
		rawRef = item.EvidenceID
		if err := o.addAttemptEvidence(ctx, w.WorkspaceID, a.AttemptID, []string{rawRef}); err != nil {
			return withhold(err)
		}
	}
	// Receipt persistence and returning a result to the author are separate
	// boundaries; the result receipt records whether delivery completed.
	_, guard, e = o.workspaceBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	public := rawValue
	result.Status = "closed"
	result.ProofRef = "response-ready:" + workersup.Hash(evidenceJSON(public))
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "closure", ID: result.ResourceID, Workspace: w.WorkspaceID, Value: result}}, "backend.response_ready", a.AttemptID, map[string]any{"responseError": responseErr != nil}); e != nil {
		result.ProofRef = ""
		return withhold(e)
	}
	if responseErr != nil {
		return nil, responseErr
	}
	return &backendExchange{origin: origin, public: public, raw: rawValue, rawRef: rawRef}, nil
}
