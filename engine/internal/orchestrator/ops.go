package orchestrator

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

func getString(p map[string]any, key string) string { s, _ := p[key].(string); return s }
func object(p map[string]any, key string) map[string]any {
	m, _ := p[key].(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}
func (o *Orchestrator) Op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any) (any, error) {
	return o.op(ctx, principal, workspace, attemptID, operation, params, nil)
}

func (o *Orchestrator) op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any, authoredRequest map[string]any) (any, error) {
	modelAction := getString(authoredRequest, "operation") == "agent.act"
	if principal.Kind != "worker" || principal.AttemptID != attemptID || !principal.Has("attempt", workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	leave, err := o.enterAttemptOp(attemptID)
	if err != nil {
		return nil, err
	}
	defer leave()
	var a contracts.Attempt
	if _, e := o.Store.Get(ctx, "attempt", attemptID, &a); e != nil {
		return nil, e
	}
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
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return nil, e
	}
	w, e = o.frozenWorkspace(ctx, a, w)
	if e != nil {
		return nil, e
	}
	switch operation {
	case "net.proxy":
		// This route-only endpoint names the frozen App as a managed run client.
		// Run cleanup retires that App process once; it never clears App data.
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.Net.ProxyEndpoint(ctx, workspace, a.DeviceID, a.RunID, a.BindingID)
	case "web.targets", "web.bind", "web.inspect":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.webOperation(ctx, w, a, operation, params)
	case "check.web":
		return o.checkWeb(ctx, w, a, params)
	case "agent.check":
		return o.agentCheck(ctx, workspace, w, a, params)
	case "agent.query":
		return o.agentQuery(ctx, workspace, a, params)
	case "screen.read":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.readScreenText(ctx, workspace, a, params)
	case "resolve":
		return o.resolveSelectors(ctx, workspace, a, params)
	case "agent.locate":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return o.locateVisualTarget(ctx, workspace, a, params)
	case "agent.targetInput":
		return o.inputVisualTarget(ctx, principal, workspace, a, params)
	case "agent.act":
		goal := getString(params, "goal")
		if goal == "" {
			return nil, errors.New("AGENT_GOAL_REQUIRED")
		}
		public, leaveAction, err := o.enterAgentAction(ctx, a.AttemptID)
		if err != nil {
			return nil, err
		}
		defer leaveAction()
		inputID := getString(params, "inputId")
		request := map[string]any{"operation": "agent.act", "params": params}
		if prior, exists, err := o.priorModelInput(ctx, workspace, a, inputID, request); exists || err != nil {
			return map[string]any{"action": prior.Operation, "publicExplanation": "", "result": prior}, err
		}
		decisionID, cachedDecision, err := o.beginAgentDecision(ctx, workspace, a, inputID, request)
		if err != nil {
			return nil, err
		}
		if cachedDecision != nil {
			return cachedDecision, nil
		}
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, &authority.Error{Code: "INPUT_FENCED", NotAdmitted: true}
		}
		if o.Model == nil {
			return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
		}
		observation, err := o.agentObservation(ctx, workspace, a)
		if err != nil {
			return nil, err
		}
		config, session, err := o.agentModel(ctx, workspace, a.AttemptID)
		if err != nil {
			return nil, err
		}
		refs := nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
		hints := object(params, "hints")
		if len(hints) > 0 {
			hintBytes, _ := json.Marshal(hints)
			goal += "\nOptional author hints (never authoritative): " + string(hintBytes)
		}
		pc, _, err := o.privacyBoundary(ctx, workspace)
		if err != nil {
			return nil, err
		}
		decision, err := o.Model.Decide(ctx, workspace, a.AttemptID, config, session, "ModelAction", refs, public.history.Goal(goal, pc))
		if err != nil {
			return nil, err
		}
		if err := validateAgentEvidenceRefs(decision, refs); err != nil {
			return nil, err
		}
		action := getString(decision, "action")
		if action == "finish" || action == "wait" {
			return decision, o.finishAgentDecision(ctx, workspace, decisionID, decision)
		}
		if action != "tap" && action != "type" && action != "swipe" && action != "key" {
			return nil, errors.New("MODEL_ACTION_UNSUPPORTED")
		}
		actionParams := object(decision, "params")
		fresh, actionParams, err := o.refreshModelAction(ctx, workspace, a, observation, action, actionParams)
		if err != nil {
			return nil, err
		}
		// The author runtime owns one input identity before inference. The model
		// supplies no identity; Authority keeps the authored and final payload
		// hashes on the same input record.
		result, err := o.dispatchModelInput(ctx, principal, workspace, a, inputID, action, actionParams, fresh.ObsID, request)
		if result.InputID != "" {
			public.history.Native(result, getString(decision, "publicExplanation"), fresh.TreeRef, fresh.ScreenshotRef)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"action": action, "publicExplanation": getString(decision, "publicExplanation"), "result": result}, nil
	case "agent.watch":
		return o.agentWatch(ctx, workspace, a, params)
	case "launch", "terminate", "background", "tap", "type", "swipe", "key", "gesture", "drag", "pinch", "web.click", "web.fill", "web.scroll":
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
		actual["app"] = target
		if modelAction && containsSecretMarker(actual) {
			return nil, errors.New("MODEL_SECRET_INPUT_FORBIDDEN")
		}
		if operation == "launch" || operation == "background" {
			var def workersup.Definition
			if _, err := o.Store.Get(ctx, "definition", a.DefinitionHash, &def); err != nil {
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

		obsID := ""
		if authority.RequiresObservation(operation) {
			var obs contracts.Observation
			if boundObservationID != "" {
				obs, e = o.boundObservation(ctx, workspace, a, boundObservationID)
			} else {
				obs, e = o.Authority.Observe(ctx, workspace, a.HoldID)
			}
			if e != nil {
				return nil, e
			}
			if e = o.addAttemptEvidence(ctx, workspace, a.AttemptID, nonEmptyRefs(obs.TreeRef, obs.ScreenshotRef)); e != nil {
				return nil, e
			}
			obsID = obs.ObsID
		}
		if operation == "type" {
			if modelAction {
				if _, ok := actual["text"].(map[string]any); ok {
					return nil, errors.New("MODEL_SECRET_INPUT_FORBIDDEN")
				}
			}
			if ref, ok := actual["text"].(map[string]any); ok {
				secretRef := getString(ref, "$secret")
				allowed := false
				refs, _ := w.Policy["secretRefs"].([]any)
				for _, v := range refs {
					if v == secretRef {
						allowed = true
					}
				}
				if !allowed {
					return nil, errors.New("SECRET_REF_NOT_ALLOWED")
				}
				pc, _, e := o.privacyBoundary(ctx, workspace)
				if e != nil {
					return nil, e
				}
				secret, e := pc.Secret(secretRef)
				if e != nil {
					return nil, e
				}
				k, e := o.Privacy.WorkspaceKey(workspace)
				if e != nil {
					return nil, e
				}
				mac := hmac.New(sha256.New, k)
				mac.Write(secret)
				actual["text"] = map[string]any{"$secret": secretRef, "$version": hex.EncodeToString(mac.Sum(nil))}
				opaque := actual["text"]
				_ = opaque /* authority persists reference only; provider resolution is a privileged final step */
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
		if e != nil {
			var uncertain *authority.Error
			if errors.As(e, &uncertain) && uncertain.Code == "INPUT_UNCERTAIN" {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				hold, readErr := o.Authority.Hold(stopCtx, a.HoldID, workspace)
				if readErr == nil && hold.OwnerKind == "run" && hold.OwnerID == a.RunID && hold.DeviceID == a.DeviceID {
					_ = o.stopOwnedRunHold(stopCtx, workspace, hold)
				}
				cancel()
			}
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
		return o.attemptObservation(ctx, workspace, a)
	case "wait":
		timeout := durationParam(params, 10000)
		end := time.Now().Add(timeout)
		readCtx, cancel := context.WithDeadline(ctx, end)
		defer cancel()
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !time.Now().Before(end) {
				return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
			}
			obs, e := o.attemptObservation(readCtx, workspace, a)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !time.Now().Before(end) {
				return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
			}
			if e != nil {
				if authority.ObservationFailureCode(e) != "OBSERVATION_CAPTURE_CHANGED" {
					return nil, e
				}
			} else {
				matches, err := resolveCapturedSelector(obs, object(params, "selector"))
				if err != nil {
					return nil, err
				}
				if len(matches) == 1 && authority.Visible(matches[0]) {
					if !time.Now().Before(end) {
						return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
					}
					return obs, nil
				}
			}
			select {
			case <-readCtx.Done():
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
			case <-time.After(150 * time.Millisecond):
			}
		}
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
		item, releaseEvidence, e := o.Evidence.PutPinned(ctx, workspace, "author_value", []byte(`{"method":"author-value"}`), false, "masked")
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

func (o *Orchestrator) attemptObservation(ctx context.Context, workspace string, a contracts.Attempt) (contracts.Observation, error) {
	observation, err := o.Authority.Observe(ctx, workspace, a.HoldID)
	if err != nil {
		return contracts.Observation{}, err
	}
	if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)); err != nil {
		return contracts.Observation{}, err
	}
	return observation, nil
}

func (o *Orchestrator) agentObservation(ctx context.Context, workspace string, a contracts.Attempt) (contracts.Observation, error) {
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
	observation, err := o.attemptObservation(ctx, workspace, a)
	if err != nil {
		return contracts.Observation{}, err
	}
	if observation.Mask != "masked" || !observation.AfterSettled {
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
	if err != nil || observation.DeviceID != a.DeviceID || observation.Mask != "masked" || !observation.AfterSettled {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_STALE")
	}
	if err := o.Authority.CurrentObservation(ctx, workspace, a.HoldID, observation); err != nil {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_STALE")
	}
	return observation, nil
}

// Model latency is not native latency. Refresh after inference and prove that
// the model's target/context is unchanged before using a current capture.
func (o *Orchestrator) refreshModelAction(ctx context.Context, workspace string, a contracts.Attempt, original contracts.Observation, operation string, params map[string]any) (contracts.Observation, map[string]any, error) {
	if containsSecretMarker(params) {
		return contracts.Observation{}, nil, errors.New("MODEL_SECRET_INPUT_FORBIDDEN")
	}
	current, err := o.agentObservation(ctx, workspace, a)
	if err != nil {
		return current, nil, err
	}
	sameJSON := func(a, b any) bool {
		left, _ := json.Marshal(a)
		right, _ := json.Marshal(b)
		return bytes.Equal(left, right)
	}
	if current.DeviceID != original.DeviceID || current.Epoch != original.Epoch || current.ProviderInstance != original.ProviderInstance || current.StudioInstanceID != original.StudioInstanceID || current.PrivacyFingerprint != original.PrivacyFingerprint || current.AppContext != original.AppContext || current.InputStateHash != original.InputStateHash || !sameJSON(current.Viewport, original.Viewport) {
		return current, nil, errors.New("MODEL_CONTEXT_CHANGED")
	}
	actual := make(map[string]any, len(params))
	for key, value := range params {
		actual[key] = value
	}
	// Native node IDs are capture-local. Prove leaf identity and the complete
	// query again; an unchanged leaf does not imply unchanged ancestry/children.
	nodeIdentity := func(node contracts.UINode) contracts.UINode { node.NodeID = ""; node.Children = nil; return node }
	if selector := object(params, "selector"); len(selector) > 0 {
		resolution, resolveErr := authority.ResolveSelector(original, selector)
		if resolveErr != nil || !resolution.Complete || len(resolution.Nodes) != 1 || !authority.Visible(resolution.Nodes[0]) || !resolution.Nodes[0].Enabled {
			return current, nil, errors.New("MODEL_TARGET_UNAVAILABLE")
		}
		selected := resolution.Nodes
		matches := []contracts.UINode{}
		var walk func([]contracts.UINode)
		walk = func(nodes []contracts.UINode) {
			for _, node := range nodes {
				if sameJSON(nodeIdentity(node), nodeIdentity(selected[0])) {
					matches = append(matches, node)
				}
				walk(node.Children)
			}
		}
		walk(current.Tree)
		if len(matches) != 1 {
			return current, nil, errors.New("MODEL_TARGET_CHANGED")
		}
		refreshed := selector
		if err := authority.ValidatePortableSelector(selector); err != nil {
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
		freshResolution, freshErr := authority.ResolveSelector(current, refreshed)
		if freshErr != nil || !freshResolution.Complete || len(freshResolution.Nodes) != 1 || freshResolution.Nodes[0].NodeID != matches[0].NodeID {
			return current, nil, errors.New("MODEL_TARGET_CHANGED")
		}
		actual["selector"] = refreshed
	} else {
		var withoutIDs func([]contracts.UINode) []contracts.UINode
		withoutIDs = func(nodes []contracts.UINode) []contracts.UINode {
			out := make([]contracts.UINode, len(nodes))
			for i, node := range nodes {
				out[i] = node
				out[i].NodeID = ""
				out[i].Children = withoutIDs(node.Children)
			}
			return out
		}
		if !sameJSON(withoutIDs(current.Tree), withoutIDs(original.Tree)) {
			return current, nil, errors.New("MODEL_CONTEXT_CHANGED")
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
	if operation != "tap" && operation != "type" && operation != "key" && operation != "swipe" {
		return current, nil, errors.New("MODEL_ACTION_UNSUPPORTED")
	}
	return current, actual, nil
}

func containsSecretMarker(value any) bool {
	switch current := value.(type) {
	case map[string]any:
		if _, ok := current["$secret"]; ok {
			return true
		}
		for _, child := range current {
			if containsSecretMarker(child) {
				return true
			}
		}
	case []any:
		for _, child := range current {
			if containsSecretMarker(child) {
				return true
			}
		}
	}
	return false
}

func (o *Orchestrator) agentQuery(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	if o.Model == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	instruction := getString(params, "instruction")
	if instruction == "" {
		return nil, errors.New("AGENT_QUERY_INSTRUCTION_REQUIRED")
	}
	schema := object(params, "schema")
	if len(schema) == 0 {
		return nil, errors.New("AGENT_QUERY_SCHEMA_REQUIRED")
	}
	observation, err := o.agentObservation(ctx, workspace, a)
	if err != nil {
		return nil, err
	}
	config, session, err := o.agentModel(ctx, workspace, a.AttemptID)
	if err != nil {
		return nil, err
	}
	schemaBytes, _ := json.Marshal(schema)
	goal := instruction + "\nReturn value matching this JSON schema: " + string(schemaBytes)
	decision, err := o.Model.Decide(ctx, workspace, a.AttemptID, config, session, "AgentQuery", nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef), goal)
	if err != nil {
		return nil, err
	}
	if err := validateAgentEvidenceRefs(decision, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)); err != nil {
		return nil, err
	}
	value, ok := decision["value"]
	if !ok {
		return nil, errors.New("MODEL_QUERY_VALUE_MISSING")
	}
	if err := contracts.ValidateJSONSchema(schema, value); err != nil {
		return nil, errors.New("AGENT_QUERY_SCHEMA_MISMATCH")
	}
	if err := o.verifyObservationPrivacy(ctx, workspace, observation); err != nil {
		return nil, err
	}
	return value, nil
}

func (o *Orchestrator) agentWatch(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	if o.Model == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	instruction := getString(params, "instruction")
	if instruction == "" {
		return nil, errors.New("AGENT_WATCH_INSTRUCTION_REQUIRED")
	}
	schema := object(params, "schema")
	if len(schema) == 0 {
		return nil, errors.New("AGENT_WATCH_SCHEMA_REQUIRED")
	}
	duration := durationParam(params, 2500)
	if raw, ok := numericValue(params["durationMs"]); ok {
		duration = durationParam(map[string]any{"timeoutMs": raw}, 2500)
	}
	interval := durationParam(params, 500)
	if raw, ok := numericValue(params["intervalMs"]); ok {
		interval = durationParam(map[string]any{"timeoutMs": raw}, 500)
	}
	maxFrames := 6
	if raw, ok := numericValue(params["maxFrames"]); ok && raw >= 1 && raw <= 64 {
		maxFrames = int(raw)
	}
	watchCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	frames := []map[string]any{}
	result := func(status string) (any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(frames) < 2 {
			status = "incomplete"
		}
		observations := make([]contracts.Observation, 0, len(frames))
		for _, frame := range frames {
			observations = append(observations, frame["observation"].(contracts.Observation))
		}
		if len(observations) > 0 {
			if err := o.verifyObservationPrivacy(ctx, workspace, observations...); err != nil {
				return nil, err
			}
		}
		return map[string]any{"frames": frames, "status": status}, nil
	}
	interrupted := func(err error) (any, error) {
		if watchCtx.Err() != nil && ctx.Err() == nil {
			return result("incomplete")
		}
		return nil, err
	}
	schemaBytes, _ := json.Marshal(schema)
	for len(frames) < maxFrames {
		if watchCtx.Err() != nil {
			return result("complete")
		}
		observation, err := o.agentObservation(watchCtx, workspace, a)
		if err != nil {
			return interrupted(err)
		}
		config, session, err := o.agentModel(watchCtx, workspace, a.AttemptID)
		if err != nil {
			return interrupted(err)
		}
		goal := instruction + "\nReturn value matching this JSON schema: " + string(schemaBytes)
		decision, err := o.Model.Decide(watchCtx, workspace, a.AttemptID, config, session, "AgentQuery", nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef), goal)
		if err != nil {
			return interrupted(err)
		}
		if watchCtx.Err() != nil {
			return result("incomplete")
		}
		if err := validateAgentEvidenceRefs(decision, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)); err != nil {
			return nil, err
		}
		value := decision["value"]
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			return nil, errors.New("AGENT_WATCH_SCHEMA_MISMATCH")
		}
		frames = append(frames, map[string]any{"observation": observation, "value": value, "publicExplanation": decision["publicExplanation"], "evidenceRefs": decision["evidenceRefs"]})
		if len(frames) >= maxFrames {
			return result("incomplete")
		}
		timer := time.NewTimer(interval)
		select {
		case <-watchCtx.Done():
			timer.Stop()
			return result("complete")
		case <-timer.C:
		}
	}
	return result("incomplete")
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
		return nil
	}
	err = o.Store.Batch(ctx, []store.Doc{{Kind: "attempt", ID: attemptID, Workspace: workspace, Value: attempt, Expected: &revision}}, "attempt.agent_evidence", attemptID, map[string]any{"refs": refs})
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
	if n > 60000 {
		n = 60000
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

func captureExecutedAssertion(pc *privacy.Context, check contracts.CheckResult, requests ...executedCheckRequest) *contracts.ExecutedCheckAssertion {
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
		if branch != "visual" || key != "evidenceId" && key != "hash" {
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
	if branch == "network" {
		params["sourceStrength"] = check.SourceStrength
		if check.SourceStrength == "" {
			params["sourceStrength"] = defaultStrength("network")
		}
	}
	value := map[string]any{"state": "available", "privacyFingerprint": pc.Fingerprint(), branch: params}
	var assertion contracts.ExecutedCheckAssertion
	raw, err := json.Marshal(value)
	if err != nil || contracts.Validate("ExecutedCheckAssertion", value) != nil || contracts.DecodeJSON(raw, &assertion) != nil {
		return unavailable("request_unavailable")
	}
	if !equalAssertionJSON(assertion, pc.RedactValue(assertion)) {
		return unavailable("privacy_redacted")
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
		if i.AttemptID == a.AttemptID && (i.Settlement == "unknown_maybe_dispatched" || i.Settlement == "unknown_in_flight") {
			c.AfterUnknownInput = true
		}
	}
	pc, guard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	c.Message = pc.RedactValue(message).(string)
	c.Assertion = captureExecutedAssertion(pc, frozen, request...)
	if err := contracts.Validate("CheckResult", c); err != nil {
		return contracts.CheckResult{}, errors.New("INVALID_CHECK_RESULT")
	}
	a.Checks[index] = c
	a.EvidenceRefs = append(a.EvidenceRefs, refs...)
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "attempt", ID: a.AttemptID, Workspace: w.WorkspaceID, Value: a, Expected: &revision}}, "attempt.check_recorded", a.AttemptID, pc.RedactValue(map[string]any{"obligationId": id, "status": c.Status})); e != nil {
		return contracts.CheckResult{}, e
	}
	view, e := o.protectedValue(ctx, w.WorkspaceID, c)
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
	if matcher := getString(p, "matcher"); matcher != "text" && matcher != "visible" && matcher != "checked" {
		return contracts.CheckResult{}, errors.New("UNKNOWN_UI_MATCHER")
	}
	if getString(p, "matcher") == "text" {
		if _, ok := p["expected"].(string); !ok {
			return contracts.CheckResult{}, errors.New("UI_TEXT_EXPECTATION_REQUIRED")
		}
	}
	if getString(p, "matcher") == "checked" {
		if _, ok := p["expected"].(bool); !ok {
			return contracts.CheckResult{}, errors.New("UI_CHECKED_EXPECTATION_REQUIRED")
		}
	}
	d, e := o.Authority.Device(ctx, a.DeviceID)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	selector := object(p, "selector")
	status, message := "fail", "element did not satisfy the expectation"
	var obs contracts.Observation
	waitBudget := time.Duration(0)
	observationID := getString(p, "observationId")
	if _, explicit := p["timeoutMs"]; explicit && observationID == "" {
		waitBudget = durationParam(p, 10000)
	}
	end := time.Now().Add(waitBudget)
	readCtx := ctx
	if waitBudget > 0 {
		var cancel context.CancelFunc
		readCtx, cancel = context.WithDeadline(ctx, end)
		defer cancel()
	}
waiting:
	for {
		if err := ctx.Err(); err != nil {
			return contracts.CheckResult{}, err
		}
		if waitBudget > 0 && !time.Now().Before(end) {
			if obs.ObsID == "" {
				status, message = "unverified", "observation unavailable: OBSERVATION_TIMEOUT"
			}
			break
		}
		var current contracts.Observation
		var observeErr error
		if observationID != "" {
			current, observeErr = o.boundObservation(readCtx, w.WorkspaceID, a, observationID)
		} else {
			current, observeErr = o.attemptObservation(readCtx, w.WorkspaceID, a)
		}
		if err := ctx.Err(); err != nil {
			return contracts.CheckResult{}, err
		}
		if waitBudget > 0 && !time.Now().Before(end) {
			return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", []string{}, "observation unavailable: OBSERVATION_TIMEOUT", executedCheckRequest{"check.ui", p})
		}
		if observeErr != nil {
			code := authority.ObservationFailureCode(observeErr)
			if waitBudget == 0 || code != "OBSERVATION_CAPTURE_CHANGED" {
				return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", []string{}, "observation unavailable: "+code, executedCheckRequest{"check.ui", p})
			}
			// A changing read has no frame to assert against. Never reuse a
			// prior iteration's evidence or turn its old match into a pass.
			obs = contracts.Observation{}
			status, message = "unverified", "observation unavailable: "+code
		} else {
			obs = current
			matches, scopeErr := resolveCapturedSelector(obs, selector)
			if scopeErr != nil {
				return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", []string{obs.TreeRef, obs.ScreenshotRef}, scopeErr.Error(), executedCheckRequest{"check.ui", p})
			}
			status, message = "fail", "element did not satisfy the expectation"
			if selectorNeedsMaskedText(obs.Tree, selector) {
				status = "unverified"
				message = "selector requires text hidden by the workspace privacy policy"
				break
			}
			if len(matches) == 1 && authority.Visible(matches[0]) {
				if getString(p, "matcher") == "checked" && matches[0].Checked == nil {
					status, message = "unverified", "native checked state is unavailable"
				} else if getString(p, "matcher") == "checked" && *matches[0].Checked != p["expected"].(bool) {
					message = "native checked state has not reached the expected value"
				} else if getString(p, "matcher") == "text" && matches[0].Sensitive {
					status = "unverified"
					message = "text comparison requires protected original text; only a masked observation is available"
				} else if getString(p, "matcher") == "text" && matches[0].Text != getString(p, "expected") {
					message = "matched element text has not reached the expected value"
				} else if obs.AppContext != w.Apps[d.Platform] && !contains(w.AllowedApps[d.Platform], obs.AppContext) {
					status = "unverified"
					message = "foreground App is outside the declared workspace scope"
				} else if !obs.AfterSettled || obs.Mask != "masked" {
					status = "unverified"
					message = "observation is not a settled masked observation"
				} else {
					if waitBudget > 0 && !time.Now().Before(end) {
						return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", []string{}, "observation unavailable: OBSERVATION_TIMEOUT", executedCheckRequest{"check.ui", p})
					}
					status = "pass"
					message = ""
					break
				}
			}
		}
		if waitBudget == 0 || !time.Now().Before(end) {
			break
		}
		select {
		case <-readCtx.Done():
			if err := ctx.Err(); err != nil {
				return contracts.CheckResult{}, err
			}
			break waiting
		case <-time.After(100 * time.Millisecond):
		}
	}
	return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", status, nonEmptyRefs(obs.TreeRef, obs.ScreenshotRef), message, executedCheckRequest{"check.ui", p})
}

func selectorNeedsMaskedText(nodes []contracts.UINode, selector map[string]any) bool {
	if _, needsText := selector["text"]; !needsText {
		return false
	}
	for _, node := range nodes {
		if node.Sensitive {
			possible := true
			for key, value := range selector {
				switch key {
				case "text":
				case "id":
					possible = possible && node.ID == value
				case "nodeId":
					possible = possible && node.NodeID == value
				default:
					possible = false
				}
			}
			if possible {
				return true
			}
		}
		if selectorNeedsMaskedText(node.Children, selector) {
			return true
		}
	}
	return false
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
				item, releaseEvidence, e := o.Evidence.PutPinned(ctx, w.WorkspaceID, "network_flow", evidenceJSON(*selected), false, "masked")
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
	public any
	raw    any
	rawRef string
}

func (o *Orchestrator) exchangeBackend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any, captureRaw bool) (exchange *backendExchange, resultErr error) {
	method := getString(p, "method")
	if method != "GET" && method != "POST" && method != "DELETE" && method != "PUT" {
		return nil, errors.New("BACKEND_METHOD_NOT_ALLOWED")
	}
	if len(w.BackendOrigins) != 1 {
		return nil, errors.New("declare one explicit test backend origin")
	}
	base, e := url.Parse(w.BackendOrigins[0])
	if e != nil || base.Host == "" || base.User != nil {
		return nil, errors.New("invalid backend origin")
	}
	rel, e := url.Parse(getString(p, "path"))
	if e != nil || rel.IsAbs() || rel.Host != "" || !strings.HasPrefix(rel.Path, "/") || strings.HasPrefix(rel.Path, "//") {
		return nil, errors.New("BACKEND_PATH_OUT_OF_SCOPE")
	}
	target := base.ResolveReference(rel)
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("BACKEND_SCHEME_NOT_ALLOWED")
	}
	materialization, materializationGuard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return nil, e
	}
	uses := []backendSecretUse{}
	body, e := resolveBackendSecrets(w, materialization, p["body"], "", &uses)
	if e != nil {
		return nil, e
	}
	pc, guard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return nil, e
	}
	if materializationGuard.Expected == nil || guard.Expected == nil || *materializationGuard.Expected != *guard.Expected {
		return nil, errors.New("WORKSPACE_PRIVACY_POLICY_CHANGED")
	}
	if e = o.checkBackendSecretPolicy(ctx, w.WorkspaceID, guard, pc, uses); e != nil {
		return nil, e
	}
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
		result.Reason = "author response was not completed under current privacy policy"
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
	pc, guard, e = o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	receipt := map[string]any{"method": method, "path": pc.RedactValue(rel.String()), "requestHash": workersup.Hash(pc.Redact(bytesBody)), "responseHash": workersup.Hash(pc.Redact(b)), "status": resp.StatusCode}
	if e = o.Store.Batch(ctx, []store.Doc{guard, privacyAudit(w.WorkspaceID, "backend.receipt", a.AttemptID, receipt)}, "backend.receipt", a.AttemptID, receipt); e != nil {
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
		item, releaseEvidence, err := o.Evidence.PutPinned(ctx, w.WorkspaceID, "response_body", b, true, "unmasked")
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
	// boundaries; a policy/Keychain change between them must withhold the latter.
	pc, guard, e = o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	public := pc.RedactValue(rawValue)
	result.Status = "closed"
	result.ProofRef = "redacted-response-ready:" + workersup.Hash(evidenceJSON(public))
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "closure", ID: result.ResourceID, Workspace: w.WorkspaceID, Value: result}}, "backend.response_ready", a.AttemptID, map[string]any{"privacyFingerprint": pc.Fingerprint(), "responseError": responseErr != nil}); e != nil {
		result.ProofRef = ""
		return withhold(e)
	}
	if responseErr != nil {
		return nil, responseErr
	}
	return &backendExchange{public: public, raw: rawValue, rawRef: rawRef}, nil
}

type backendSecretUse struct{ ref, path, value string }

func (o *Orchestrator) checkBackendSecretPolicy(ctx context.Context, workspace string, guard store.Doc, pc *privacy.Context, uses []backendSecretUse) error {
	var current contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", workspace, &current)
	if err != nil {
		return err
	}
	if guard.Expected == nil || revision != *guard.Expected {
		return errors.New("WORKSPACE_PRIVACY_POLICY_CHANGED")
	}
	for _, use := range uses {
		if !declaredString(current.Policy["secretRefs"], use.ref) || !declaredString(current.Policy["backendSecretFields"], use.path) {
			return errors.New("BACKEND_SECRET_POLICY_CHANGED")
		}
		latest, secretErr := pc.Secret(use.ref)
		if secretErr != nil || !bytes.Equal(latest, []byte(use.value)) {
			return errors.New("BACKEND_SECRET_VERSION_CHANGED")
		}
	}
	return nil
}

func declaredString(values any, target string) bool {
	switch items := values.(type) {
	case []string:
		return contains(items, target)
	case []any:
		for _, value := range items {
			if value == target {
				return true
			}
		}
	}
	return false
}

func resolveBackendSecrets(w contracts.Workspace, pc *privacy.Context, v any, path string, uses *[]backendSecretUse) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		if ref, ok := x["$secret"].(string); ok {
			allowed := false
			fields, _ := w.Policy["backendSecretFields"].([]any)
			for _, f := range fields {
				if f == path {
					allowed = true
				}
			}
			if !allowed {
				return nil, errors.New("BACKEND_SECRET_FIELD_NOT_ALLOWED")
			}
			refs, _ := w.Policy["secretRefs"].([]any)
			refAllowed := false
			for _, item := range refs {
				if item == ref {
					refAllowed = true
				}
			}
			if !refAllowed {
				return nil, errors.New("SECRET_REF_NOT_ALLOWED")
			}
			b, e := pc.Secret(ref)
			if e == nil {
				*uses = append(*uses, backendSecretUse{ref: ref, path: path, value: string(b)})
			}
			return string(b), e
		}
		out := map[string]any{}
		for k, item := range x {
			child := k
			if path != "" {
				child = path + "." + k
			}
			r, e := resolveBackendSecrets(w, pc, item, child, uses)
			if e != nil {
				return nil, e
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			r, e := resolveBackendSecrets(w, pc, item, fmt.Sprintf("%s[%d]", path, i), uses)
			if e != nil {
				return nil, e
			}
			out[i] = r
		}
		return out, nil
	default:
		return x, nil
	}
}
