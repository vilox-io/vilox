package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type Error struct {
	Code        string
	InputID     string
	Settlement  string
	NotAdmitted bool
	Cause       error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }

type Authority struct {
	preparations    map[string]*preparationCall
	connections     map[string]*connectionCall
	live            map[string]map[string]*liveCall
	poisoned        atomic.Bool
	Store           *store.Store
	Evidence        *evidence.Store
	WebViews        *webview.Manager
	AppSources      AppSourceManager
	providers       map[string]providers.Provider
	mu              sync.Mutex
	discovery       sync.Mutex
	lanes           map[string]*deviceLane
	settle          time.Duration
	lifecycleSettle time.Duration
	start           time.Time
	studioInstance  string
}

func New(s *store.Store, ev *evidence.Store, ps []providers.Provider) *Authority {
	m := map[string]providers.Provider{}
	for _, v := range ps {
		m[v.Platform()] = v
	}
	return &Authority{preparations: map[string]*preparationCall{}, connections: map[string]*connectionCall{}, Store: s, Evidence: ev, providers: m, lanes: map[string]*deviceLane{}, live: map[string]map[string]*liveCall{}, settle: 20 * time.Second, lifecycleSettle: 3 * time.Minute, start: time.Now(), studioInstance: store.ID("studio")}
}
func (a *Authority) SetSettleTimeoutForTest(t time.Duration) {
	a.settle = t
	a.lifecycleSettle = t
}
func (a *Authority) deviceLane(id string) *deviceLane {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.lanes[id]
	if m == nil {
		m = &deviceLane{state: deviceLock{token: make(chan struct{}, 1)}, native: make(chan struct{}, 1)}
		a.lanes[id] = m
	}
	return m
}
func (a *Authority) lane(id string) *deviceLock { return &a.deviceLane(id).state }
func (a *Authority) Device(ctx context.Context, id string) (contracts.Device, error) {
	var d contracts.Device
	_, e := a.Store.Get(ctx, "device", id, &d)
	return d, e
}
func (a *Authority) SetAlias(ctx context.Context, device, alias string) (contracts.Device, error) {
	lock := a.lane(device)
	lock.Lock()
	defer lock.Unlock()
	d, e := a.Device(ctx, device)
	if e != nil {
		return d, e
	}
	d.Alias = alias
	return d, a.Store.Put(ctx, "device", device, "", d)
}
func (a *Authority) Acquire(ctx context.Context, workspace, device, owner, kind string) (contracts.Hold, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.Hold{}, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	m := a.lane(device)
	m.Lock()
	defer m.Unlock()
	d, e := a.Device(ctx, device)
	if e != nil {
		return contracts.Hold{}, e
	}
	if d.Fenced {
		return contracts.Hold{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if d.HoldID != "" {
		return contracts.Hold{}, errors.New("DEVICE_BUSY")
	}
	h := contracts.Hold{HoldID: store.ID("hold"), DeviceID: device, WorkspaceID: workspace, OwnerID: owner, OwnerKind: kind, Epoch: d.Epoch, SessionID: d.SessionID, State: "active", RenewedAt: store.Now()}
	if kind == "manual" {
		h.PrincipalID = owner
		h.OwnerID = h.HoldID
	}
	if kind == "manual" {
		h.ExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	}
	d.HoldID = h.HoldID
	docs := []store.Doc{{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, {Kind: "device", ID: device, Value: d}}
	if kind == "run" {
		resource := lifecycle.DeviceExecutionResource(h)
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource})
	}
	e = a.Store.Batch(ctx, docs, "hold.acquired", h.HoldID, nil)
	return h, e
}
func (a *Authority) Hold(ctx context.Context, id, workspace string) (contracts.Hold, error) {
	var h contracts.Hold
	_, e := a.Store.Get(ctx, "hold", id, &h)
	if e == nil && h.WorkspaceID != workspace {
		e = errors.New("FORBIDDEN")
	}
	return h, e
}
func terminal(r contracts.Receipt) bool {
	return !r.ActiveContact && r.TerminalBasis != "" && (r.Outcome == "rejected_before_effect" || r.Outcome == "native_settled_ok" || r.Outcome == "native_settled_error")
}
func matches(i contracts.NativeInput, r contracts.Receipt) bool {
	return r.InputID == i.InputID && r.PayloadHash == i.PayloadHash && r.Epoch == i.Epoch && r.SessionID == i.SessionID
}
func pending(i contracts.NativeInput) bool {
	return i.Settlement == "running"
}
func (a *Authority) Input(ctx context.Context, workspace, hold, attempt, id, op string, params map[string]any, sourceID string) (contracts.NativeInput, error) {
	return a.input(ctx, workspace, hold, attempt, id, op, params, sourceID, "", nil, false)
}

// RetireRunApp admits only the finalizer's preclaimed termination of the
// frozen App after managed producers have closed. It keeps the original hold.
func (a *Authority) RetireRunApp(ctx context.Context, workspace, hold, id, app string) (contracts.NativeInput, error) {
	return a.input(ctx, workspace, hold, "", id, "terminate", map[string]any{"app": app}, "", "", nil, true)
}

func (a *Authority) input(ctx context.Context, workspace, hold, attempt, id, op string, params map[string]any, sourceID, requestHash string, settledState *store.InputState, retiring bool) (contracts.NativeInput, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.NativeInput{}, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	// A repeated ID is a query, including when the device or original hold is fenced.
	identity := map[string]any{"operation": op, "params": params}
	if webview.IsInput(op) {
		identity["anchorId"] = sourceID
	} else {
		identity["observationId"] = sourceID
	}
	b, e := json.Marshal(identity)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	hash := digest.Hash(b)
	queryLane := a.lane(h.DeviceID)
	queryLane.Lock()
	var prior contracts.NativeInput
	_, priorErr := a.Store.Get(ctx, "input", id, &prior)
	queryLane.Unlock()
	if priorErr == nil {
		if !sameInputRequest(prior, h, attempt, hash, requestHash) {
			return prior, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(prior) || prior.Settlement == "interrupted" {
			return prior, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: prior.Settlement}
		}
		return prior, nil
	}
	if !errors.Is(priorErr, store.ErrNotFound) {
		return prior, priorErr
	}
	if !retiring && h.State != "active" {
		return contracts.NativeInput{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	preview, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	if !retiring && preview.Fenced || preview.HoldID != h.HoldID {
		return contracts.NativeInput{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if preview.Readiness["program"].Status != "ready" {
		return contracts.NativeInput{}, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	if preview.ActiveInputID != "" {
		return contracts.NativeInput{}, &Error{Code: "DEVICE_BUSY", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if retiring && preview.Fenced {
		e = RequireControl(preview)
	} else {
		preview, e = a.ConfirmControl(ctx, preview)
	}
	if e != nil {
		return contracts.NativeInput{}, e
	}
	releaseNative, e := a.nativeTurn(ctx, h.DeviceID)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	defer releaseNative()
	var scope inputScope
	if retiring {
		scope, e = a.appRetirementPolicy(ctx, workspace, attempt, id, op, sourceID, params, h, preview)
	} else {
		scope, e = a.inputPolicy(ctx, workspace, attempt, h)
	}
	if e != nil {
		return contracts.NativeInput{}, e
	}
	policy := scope.workspace
	app, _ := params["app"].(string)
	if !inputUsesCapturedApp(op) {
		if app, e = authorizeInputAppScope(policy, preview.Platform, op, app, ""); e != nil {
			return contracts.NativeInput{}, e
		}
	}
	if err := contracts.Validate("input:"+op, params); err != nil {
		return contracts.NativeInput{}, errors.New("INVALID_INPUT_PARAMETERS")
	}
	provider := a.providers[preview.Platform]
	if provider == nil {
		return contracts.NativeInput{}, &Error{Code: "PROVIDER_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
	}
	if op == "install" || op == "reset" && params["mode"] == "reinstall" {
		artifact, _ := params["artifact"].(string)
		if err := provider.ValidateInstallArtifact(ctx, preview, app, artifact); err != nil {
			return contracts.NativeInput{}, &Error{Code: err.Error(), NotAdmitted: true}
		}
	}
	wireParams := map[string]any{}
	for k, v := range params {
		wireParams[k] = v
	}

	settleBudget, err := a.inputBudget(ctx, h, attempt, op)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	auditPayload := make(map[string]any, len(params))
	for key, value := range params {
		auditPayload[key] = value
	}
	m := a.lane(h.DeviceID)
	m.Lock()
	holdRevision, e := a.Store.GetInWorkspace(ctx, "hold", hold, workspace, &h)
	if e != nil {
		m.Unlock()
		return contracts.NativeInput{}, e
	}
	var d contracts.Device
	deviceRevision, e := a.Store.Get(ctx, "device", h.DeviceID, &d)
	if e != nil {
		m.Unlock()
		return contracts.NativeInput{}, e
	}
	var old contracts.NativeInput
	_, e = a.Store.Get(ctx, "input", id, &old)
	if e == nil {
		m.Unlock()
		if !sameInputRequest(old, h, attempt, hash, requestHash) {
			return old, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(old) || old.Settlement == "interrupted" {
			return old, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: old.Settlement}
		}
		return old, nil
	}
	if !errors.Is(e, store.ErrNotFound) {
		m.Unlock()
		return old, e
	}
	if !retiring && (d.Fenced || h.State != "active" || d.Epoch != h.Epoch) || d.HoldID != h.HoldID {
		m.Unlock()
		return old, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if d.ActiveInputID != "" {
		m.Unlock()
		return old, &Error{Code: "DEVICE_BUSY", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if !sameControlConnection(preview, d) {
		m.Unlock()
		return old, &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if e = RequireControl(d); e != nil {
		m.Unlock()
		return old, e
	}
	capabilityOperation := op
	if op == "reset" {
		mode, _ := params["mode"].(string)
		capabilityOperation = "reset." + mode
	}
	cap, ok := d.Capabilities[capabilityOperation]
	if !ok || cap.Status != "available" || (cap.CertaintyMode != "native_rpc" && cap.CertaintyMode != "verified_tool_receipt") {
		m.Unlock()
		return old, errors.New("CAPABILITY_UNAVAILABLE")
	}
	if op == "key" && len(cap.SupportedKeys) > 0 && !containsString(cap.SupportedKeys, fmt.Sprint(params["key"])) {
		m.Unlock()
		return old, errors.New("KEY_CAPABILITY_UNAVAILABLE")
	}
	var obs contracts.Observation
	var anchor webview.NativeAnchor
	if webview.IsInput(op) {
		if sourceID == "" {
			m.Unlock()
			return old, &Error{Code: "WEB_NATIVE_ANCHOR_REQUIRED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		revision, err := a.Store.GetInWorkspace(ctx, "web_native_anchor", sourceID, workspace, &anchor)
		if err != nil {
			m.Unlock()
			return old, err
		}
		inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
		if err == nil {
			err = a.webAnchorCurrent(anchor, h, d, inputs)
		}
		if err == nil {
			app, err = authorizeInputAppScope(policy, d.Platform, op, app, anchor.AppContext)
		}
		if err != nil {
			m.Unlock()
			return old, err
		}
		if a.WebViews == nil {
			m.Unlock()
			return old, errors.New("WEBVIEW_UNAVAILABLE")
		}
		wireParams["app"], auditPayload["app"] = app, app
		scope.guards = append(scope.guards, store.Doc{Kind: "web_native_anchor", ID: sourceID, Workspace: workspace, Expected: &revision, ReadOnly: true})
	}
	if RequiresObservation(op) {
		if sourceID == "" {
			m.Unlock()
			return old, &Error{Code: "OBSERVATION_REQUIRED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		if _, e = a.Store.GetInWorkspace(ctx, "observation", sourceID, workspace, &obs); e != nil {
			m.Unlock()
			return old, e
		}
		end, e := strconv.ParseInt(obs.StudioMonotonicEnd, 10, 64)
		age := time.Since(a.start) - time.Duration(end)
		if e != nil || age < 0 || age > 5*time.Second || obs.StudioInstanceID != a.studioInstance || obs.DeviceID != d.DeviceID || obs.SessionID != d.SessionID || !matchesObservationOrigin(obs, d, hold) || !obs.AfterSettled {
			m.Unlock()
			return old, &Error{Code: "STALE_OBSERVATION", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
		if err != nil {
			m.Unlock()
			return old, err
		}
		if obs.InputStateHash == "" || obs.InputStateHash != observedInputHash(h.OwnerID, d.DeviceID, inputs) {
			m.Unlock()
			return old, &Error{Code: "STALE_OBSERVATION", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}

		app, e = authorizeInputAppScope(policy, d.Platform, op, app, obs.AppContext)
		if e != nil {
			m.Unlock()
			return old, e
		}
		wireParams["app"] = app
		auditPayload["app"] = app
	}
	// Keep the original author request and hash. Only a first admission resolves
	// its expression, after both inputId queries and observation identity checks.
	var targetGuard contracts.NativeTargetGuard
	if selector, exists := params["selector"]; exists && op != "web.click" && op != "web.fill" && op != "web.scroll" {
		resolved, resolveErr := uiselect.Resolve(obs, selector)
		if resolveErr != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
			code := "LOCATOR_UNAVAILABLE"
			if resolveErr != nil {
				code = resolveErr.Error()
			} else if !resolved.Complete {
				code = uiselect.ErrFactsUnavailable.Error()
			} else if len(resolved.Nodes) > 1 {
				code = "LOCATOR_AMBIGUOUS"
			}
			m.Unlock()
			return old, &Error{Code: code, NotAdmitted: true, Settlement: "not_sent"}
		}
		node := resolved.Nodes[0]
		wireParams["selector"] = map[string]any{"nodeId": node.NodeID}
		targetGuard, e = uiselect.InputGuard(selector)
		if e != nil {
			m.Unlock()
			return old, e
		}
	}
	if d.NativeSequence >= 1<<53-1 {
		m.Unlock()
		return old, errors.New("NATIVE_SEQUENCE_EXHAUSTED")
	}
	d.NativeSequence++
	sequence := strconv.FormatInt(d.NativeSequence, 10)
	i := contracts.NativeInput{InputID: id, HoldID: h.HoldID, Sequence: sequence, SessionID: d.SessionID, CertaintyMode: cap.CertaintyMode, OwnerID: h.OwnerID, DeviceID: d.DeviceID, AttemptID: attempt, Epoch: h.Epoch, PayloadHash: hash, AuthoredRequestHash: requestHash, Operation: op, Payload: auditPayload, StudioState: "planned", Settlement: "not_sent", CreatedAt: store.Now()}
	scope.guards = append(scope.guards, store.Doc{Kind: "hold", ID: hold, Workspace: workspace, Expected: &holdRevision, ReadOnly: true}, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &deviceRevision, ReadOnly: true})
	if source, ok := a.providers[d.Platform].(providers.LifecycleSource); ok && nativeLifecycleOperation(op, params) {
		command := contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: id, SessionID: d.SessionID, Sequence: sequence, Operation: op, Params: wireParams}
		return a.inputLifecycleSource(ctx, workspace, h, d, i, command, source, &scope, settleBudget, settledState)
	}
	if e = a.commitInputAdmission(ctx, &scope, d.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: i, CreateOnly: true}}, "input.updated", id); e != nil {
		if errors.Is(e, store.ErrConflict) {
			var raced contracts.NativeInput
			if _, readErr := a.Store.Get(ctx, "input", id, &raced); readErr == nil {
				m.Unlock()
				if !sameInputRequest(raced, h, attempt, hash, requestHash) {
					return raced, errors.New("INPUT_ID_CONFLICT")
				}
				if pending(raced) || raced.Settlement == "interrupted" {
					return raced, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: raced.Settlement}
				}
				return raced, nil
			}
			m.Unlock()
			return i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		a.poisoned.Store(true)
		m.Unlock()
		return i, e
	}
	if e = ctx.Err(); e != nil {
		m.Unlock()
		return i, e
	}
	dispatch := i
	dispatch.StudioState = "dispatching"
	dispatch.Settlement = "running"
	nextDevice := d
	nextDevice.ActiveInputID = id
	if e = a.commitInputAdmission(ctx, &scope, d.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: dispatch}, {Kind: "device", ID: d.DeviceID, Value: nextDevice}}, "input.dispatching", id); e != nil {
		if errors.Is(e, store.ErrConflict) {
			m.Unlock()
			return i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		a.poisoned.Store(true)
		m.Unlock()
		return dispatch, e
	}
	i = dispatch
	d = nextDevice
	command := contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: id, SessionID: d.SessionID, Sequence: sequence, Operation: op, Params: wireParams, TargetGuard: targetGuard}
	if RequiresObservation(op) {
		command.Observation = contracts.NativeCaptureRef{CaptureSeq: obs.CaptureSeq, SessionID: obs.SessionID, AppContext: obs.AppContext, Viewport: obs.Viewport}
	}

	deadline := time.Now().Add(settleBudget)
	if outer, ok := ctx.Deadline(); ok && outer.Before(deadline) {
		deadline = outer
	}
	nativeCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	call := a.registerCall(d.DeviceID, id, cancel)
	m.Unlock()
	defer cancel()
	defer a.finishCall(d.DeviceID, id, call)
	var receipt contracts.Receipt
	var reply contracts.NativeExecutionReply
	if op == "web.click" || op == "web.fill" || op == "web.scroll" {
		receipt, e = a.WebViews.Execute(nativeCtx, d, command, anchor)
	} else if cap.CertaintyMode == "native_rpc" {
		reply, e = provider.Execute(nativeCtx, d, command)
	} else {
		tool, ok := provider.(providers.ToolExecutor)
		if !ok {
			e = errors.New("PLATFORM_TOOL_UNAVAILABLE")
		} else {
			receipt, e = tool.ExecuteTool(nativeCtx, d, command)
			if e == nil {
				receipt.PayloadHash = i.PayloadHash
			}
		}
	}
	responseAt := store.Now()
	m.Lock()
	defer m.Unlock()
	var recorded contracts.NativeInput
	if _, err := a.Store.Get(context.Background(), "input", id, &recorded); err != nil {
		i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "persist", Causes: providers.FailureCodes(err)}
		return a.uncertainLocked(workspace, i)
	}
	// Stop may have ended this session while its response was returning. The
	// interrupted trace is immutable; a late response cannot revive an attempt.
	if recorded.Settlement != "running" {
		return recorded, nil
	}
	i = recorded
	i.FinishedAt = responseAt
	if e != nil {
		i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "dispatch", Causes: providers.FailureCodes(e)}
		var transport *providers.TransportError
		if errors.As(e, &transport) && !transport.Written {
			i.Settlement = "not_sent"
			i.ErrorCode = "NATIVE_REQUEST_NOT_SENT"
		} else {
			return a.uncertainLocked(workspace, i)
		}
	} else if cap.CertaintyMode == "native_rpc" {
		replyError := contracts.Validate("NativeExecutionReply", reply)
		if reply.RequestID != id || reply.SessionID != d.SessionID {
			replyError = errors.New("NATIVE_REPLY_IDENTITY_MISMATCH")
		}
		if replyError != nil {
			i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "reply", Causes: providers.FailureCodes(replyError)}
			return a.uncertainLocked(workspace, i)
		}
		i.Execution = reply
		i.Partial = reply.Partial
		i.ErrorCode = reply.Code
		switch reply.Status {
		case "completed":
			i.Settlement = "settled_ok"
		case "failed":
			i.Settlement = "settled_error"
		case "rejected":
			i.Settlement = "rejected_before_effect"
		case "interrupted":
			return a.uncertainLocked(workspace, i)
		}
	} else {
		if !matches(i, receipt) || !terminal(receipt) || receipt.Source != "verified_tool_receipt" {
			i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "reply", Causes: []string{"NATIVE_RECEIPT_UNCONFIRMED"}}
			return a.uncertainLocked(workspace, i)
		}
		i.Receipt = receipt
		i.Partial = receipt.Partial
		switch receipt.Outcome {
		case "native_settled_ok":
			i.Settlement = "settled_ok"
		case "native_settled_error":
			i.Settlement = "settled_error"
		case "rejected_before_effect":
			i.Settlement = "rejected_before_effect"
		}
	}
	current, loadErr := a.Device(context.Background(), d.DeviceID)
	if loadErr != nil {
		a.poisoned.Store(true)
		return i, loadErr
	}
	if current.SessionID != d.SessionID || current.HoldID != h.HoldID {
		i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "state", Causes: []string{"NATIVE_SESSION_OWNER_CHANGED"}}
		return a.uncertainLocked(workspace, i)
	}
	if current.ActiveInputID == id {
		current.ActiveInputID = ""
	}
	if cap.CertaintyMode == "native_rpc" && reply.Status != "rejected" {
		confirmControl(&current, d, responseAt, "native execution RPC returned")
	}
	if cap.CertaintyMode == "native_rpc" && reply.Code == "NATIVE_SESSION_CHANGED" {
		current.Fenced = true
		current.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: responseAt, Basis: "executor session changed; this request was rejected before execution", SessionID: d.SessionID}
	}
	if err := a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: current}}, "input.settled", id, nil); err != nil {
		i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "persist", Causes: providers.FailureCodes(err)}
		return a.uncertainLocked(workspace, i)
	}
	if settledState != nil {
		state, err := a.Store.InputState(context.WithoutCancel(ctx), h.OwnerID, d.DeviceID)
		if err != nil {
			return i, err
		}
		*settledState = state
	}
	if i.Settlement == "not_sent" {
		return i, &Error{Code: i.ErrorCode, InputID: id, Settlement: i.Settlement, NotAdmitted: true}
	}
	return i, nil
}

// Native screen inputs require a native Observation. DOM inputs instead bind
// their own App-context anchor; both use the same ownership/input ledger.
func RequiresObservation(operation string) bool { return contracts.InputRequiresObservation[operation] }

func (a *Authority) uncertainLocked(workspace string, i contracts.NativeInput) (contracts.NativeInput, error) {
	i.Settlement = "interrupted"
	i.FinishedAt = store.Now()
	if i.ErrorCode == "" {
		i.ErrorCode = "NATIVE_EXECUTION_INTERRUPTED"
	}
	d, e := a.Device(context.Background(), i.DeviceID)
	if e == nil {
		d.Fenced = true
		e = a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: i.InputID, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: d}}, "input.uncertain", i.InputID, nil)
	}
	if e != nil {
		a.poisoned.Store(true)
		return i, fmt.Errorf("NATIVE_EXECUTION_INTERRUPTED: durable state unavailable; host must stop admission: %w", e)
	}
	return i, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: i.InputID, Settlement: i.Settlement}
}

// StopManual binds a human request to the exact manual owner. A delayed old
// request cannot stop a new manual session, Run, or preparation on the device.
func (a *Authority) StopManual(ctx context.Context, workspace, device, expectedHold, principal string) error {
	if expectedHold == "" || principal == "" {
		return errors.New("MANUAL_STOP_OWNER_REQUIRED")
	}
	h, err := a.Hold(ctx, expectedHold, workspace)
	if err != nil {
		return err
	}
	if h.HoldID != expectedHold || h.DeviceID != device || h.WorkspaceID != workspace || h.PrincipalID != principal || h.OwnerKind != "manual" || (h.State != "active" && h.State != "offline_hold" && h.State != "needs_attention") {
		return errors.New("MANUAL_STOP_FORBIDDEN")
	}
	return a.StopOwned(ctx, workspace, h)
}

// StopOwned admits a delayed execution stop only while its exact original
// holder still owns the lane. The caller's earlier reads are not a grant.
func (a *Authority) StopOwned(ctx context.Context, workspace string, expected contracts.Hold) error {
	return a.stopOwned(ctx, workspace, expected, false)
}

// A canceled managed-network client needs its original idle generation for the
// run's final terminate. This check shares the input admission lane: an active
// or unknown native input still takes the original immediate stop/fence path.
func (a *Authority) StopCancelledNetworkOwner(ctx context.Context, workspace string, expected contracts.Hold) error {
	return a.stopOwned(ctx, workspace, expected, true)
}

func (a *Authority) stopOwned(ctx context.Context, workspace string, expected contracts.Hold, cancelledNetwork bool) error {
	if expected.HoldID == "" || expected.DeviceID == "" || expected.OwnerID == "" || expected.WorkspaceID != workspace ||
		(expected.OwnerKind != "run" && expected.OwnerKind != "manual") {
		return errors.New("STOP_OWNER_REQUIRED")
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	d, err := a.Device(ctx, expected.DeviceID)
	if err == nil {
		var hold contracts.Hold
		hold, err = a.Hold(ctx, expected.HoldID, workspace)
		if err == nil && (d.DeviceID != expected.DeviceID || d.HoldID != expected.HoldID || hold.HoldID != expected.HoldID || hold.DeviceID != expected.DeviceID ||
			hold.WorkspaceID != expected.WorkspaceID || hold.OwnerID != expected.OwnerID || hold.OwnerKind != expected.OwnerKind ||
			hold.PrincipalID != expected.PrincipalID || hold.Epoch != expected.Epoch ||
			(hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention")) {
			err = errors.New("STOP_OWNER_CHANGED")
		}
		if err == nil && cancelledNetwork {
			var run contracts.Run
			_, err = a.Store.GetInWorkspace(ctx, "run", expected.OwnerID, workspace, &run)
			if err == nil && expected.OwnerKind != "run" {
				err = errors.New("STOP_OWNER_REQUIRED")
			}
			cancelled := run.CancelRequested || containsString(run.CancelledDeviceIDs, expected.DeviceID)
			if err == nil && cancelled && !d.Fenced && d.ActiveInputID == "" {
				var inputs []contracts.NativeInput
				inputs, err = a.Inputs(ctx, expected.OwnerID)
				unknown := false
				for _, input := range inputs {
					if input.DeviceID == d.DeviceID && pending(input) && !a.releaseResolved(ctx, input) {
						unknown = true
					}
				}
				if err == nil && !unknown {
					lane.Unlock()
					return nil
				}
			}
		}
		if err == nil {
			d, err = a.beginStopLocked(ctx, d)
		}
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	_, err = a.finishStop(ctx, workspace, d)
	return err
}

func (a *Authority) Inputs(ctx context.Context, owner string) ([]contracts.NativeInput, error) {
	rows, e := a.Store.ListOwned(ctx, "input", "", owner)
	out := []contracts.NativeInput{}
	for _, r := range rows {
		var i contracts.NativeInput
		if err := contracts.DecodeJSON(r, &i); err != nil {
			return nil, err
		}
		if i.OwnerID == owner {
			out = append(out, i)
		}
	}
	return out, e
}
func (a *Authority) ClosuresClear(ctx context.Context, owner string) (bool, error) {
	return a.ClosuresClearDevice(ctx, owner, "")
}
func (a *Authority) ClosuresClearDevice(ctx context.Context, owner, device string) (bool, error) {
	owners := map[string]string{owner: ""}
	var run contracts.Run
	if _, err := a.Store.Get(ctx, "run", owner, &run); err == nil {
		for _, id := range run.AttemptIDs {
			var attempt contracts.Attempt
			if _, err = a.Store.Get(ctx, "attempt", id, &attempt); err != nil {
				return false, err
			}
			owners[id] = attempt.DeviceID
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	for closureOwner := range owners {
		rows, e := a.Store.ListOwned(ctx, "closure", "", closureOwner)
		if e != nil {
			return false, e
		}
		for _, r := range rows {
			var c contracts.ResourceClosure
			if e = contracts.DecodeJSON(r, &c); e != nil {
				return false, e
			}
			if c.Kind == "device_hold" {
				continue
			}
			ownerDevice, related := owners[c.OwnerID]
			if !related {
				continue
			}
			closureDevice := c.DeviceID
			if closureDevice == "" {
				closureDevice = ownerDevice
			}
			if device != "" && closureDevice != "" && closureDevice != device {
				continue
			}
			if c.Critical && c.Status != "closed" && (c.Status != "superseded" || c.ProofRef == "") {
				return false, nil
			}
		}
	}
	return true, nil
}
func (a *Authority) Release(ctx context.Context, workspace, hold string) error {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	if h.State == "released" {
		return nil
	}
	m := a.lane(h.DeviceID)
	m.Lock()
	defer m.Unlock()
	h, e = a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	if h.State == "released" {
		return nil
	}

	d, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		return e
	}
	inputs, e := a.Inputs(ctx, h.OwnerID)
	if e != nil {
		return e
	}
	unknown := false
	for _, i := range inputs {
		if i.DeviceID == h.DeviceID && !a.releaseResolved(ctx, i) {
			unknown = true
		}
	}
	clear, e := a.ClosuresClearDevice(ctx, h.OwnerID, h.DeviceID)
	if e != nil {
		return e
	}
	// Releasing an owner requires resolved inputs and closed producers. Fencing
	// controls admission to the native connection, not ownership of a finished
	// task. Keep that fence for explicit preparation/reset after releasing the
	// hold; its presence alone must not create a Release/Prepare deadlock.
	if unknown || !clear {
		h.State = "needs_attention"
		if e = a.Store.Put(ctx, "hold", hold, workspace, h); e != nil {
			return e
		}
		return errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	h.State = "released"
	h.ReleaseProof = store.ID("release")
	if d.HoldID == hold {
		d.HoldID = ""
	}
	return a.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: hold, Workspace: workspace, Value: contracts.ResourceClosure{ResourceID: hold, Kind: "device_hold", OwnerScope: h.OwnerKind, OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: h.ReleaseProof}}, {Kind: "hold", ID: hold, Workspace: workspace, Value: h}, {Kind: "device", ID: d.DeviceID, Value: d}}, "hold.released", hold, map[string]any{"proof": h.ReleaseProof})
}

var ErrOwnerResourcesUnresolved = errors.New("CRITICAL_RESOURCE_UNRESOLVED")
