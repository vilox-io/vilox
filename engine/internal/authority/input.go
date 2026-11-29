package authority

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
)

// Admission owns only effect-free validation and the durable dispatch barrier.
// No native producer is entered while the device state lane is held.
type inputAdmission struct {
	authority    *Authority
	workspace    string
	attempt      string
	id           string
	operation    string
	sourceID     string
	requestHash  string
	payloadHash  string
	holder       contracts.Hold
	preview      contracts.Device
	scope        inputScope
	params       map[string]any
	wireParams   map[string]any
	auditPayload map[string]any
	app          string
	provider     providers.Provider
	budget       time.Duration
	retiring     bool
}

type inputDispatch struct {
	admission *inputAdmission
	holder    contracts.Hold
	device    contracts.Device
	input     contracts.NativeInput
	command   contracts.NativeCommand
	anchor    webview.NativeAnchor
	lifecycle providers.LifecycleSource
	nativeCtx context.Context
	cancel    context.CancelFunc
	call      *liveCall
}

func (n *inputAdmission) admit(ctx context.Context) (*inputDispatch, contracts.NativeInput, error) {
	a := n.authority
	workspace, attempt, id, op, sourceID := n.workspace, n.attempt, n.id, n.operation, n.sourceID
	h, preview, scope := n.holder, n.preview, n.scope
	hold, hash, requestHash := h.HoldID, n.payloadHash, n.requestHash
	params, wireParams, auditPayload, app := n.params, n.wireParams, n.auditPayload, n.app
	policy, retiring := scope.workspace, n.retiring
	m := a.lane(h.DeviceID)
	if err := m.LockContext(ctx); err != nil {
		return nil, contracts.NativeInput{}, err
	}
	defer m.Unlock()
	holdRevision, e := a.Store.GetInWorkspace(ctx, "hold", hold, workspace, &h)
	if e != nil {
		return nil, contracts.NativeInput{}, e
	}
	var d contracts.Device
	deviceRevision, e := a.Store.Get(ctx, "device", h.DeviceID, &d)
	if e != nil {
		return nil, contracts.NativeInput{}, e
	}
	var old contracts.NativeInput
	_, e = a.Store.Get(ctx, "input", id, &old)
	if e == nil {
		if !sameInputRequest(old, h, attempt, hash, requestHash) {
			return nil, old, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(old) || old.Settlement == "interrupted" {
			return nil, old, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: old.Settlement}
		}
		return nil, old, nil
	}
	if !errors.Is(e, store.ErrNotFound) {
		return nil, old, e
	}
	if e = inputOwnershipError(h, d, id, retiring); e != nil {
		return nil, old, e
	}
	if d.ActiveInputID != "" {
		return nil, old, &Error{Code: "DEVICE_BUSY", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if !sameControlConnection(preview, d) {
		return nil, old, &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if e = RequireControl(d); e != nil {
		return nil, old, e
	}
	if e = a.requirePreparedAppScope(ctx, d, policy); e != nil {
		return nil, old, e
	}
	capabilityOperation := op
	if op == "reset" {
		mode, _ := params["mode"].(string)
		capabilityOperation = "reset." + mode
	}
	cap, ok := d.Capabilities[capabilityOperation]
	if !ok || cap.Status != "available" || (cap.CertaintyMode != "native_rpc" && cap.CertaintyMode != "verified_tool_receipt") {
		return nil, old, errors.New("CAPABILITY_UNAVAILABLE")
	}
	if op == "act" {
		if err := validateActSupport(d, params); err != nil {
			return nil, old, err
		}
	}
	if op == "key" && len(cap.SupportedKeys) > 0 && !containsString(cap.SupportedKeys, fmt.Sprint(params["key"])) {
		return nil, old, errors.New("KEY_CAPABILITY_UNAVAILABLE")
	}
	var obs contracts.Observation
	var anchor webview.NativeAnchor
	if webview.IsInput(op) {
		if sourceID == "" {
			return nil, old, &Error{Code: "WEB_NATIVE_ANCHOR_REQUIRED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		revision, err := a.Store.GetInWorkspace(ctx, "web_native_anchor", sourceID, workspace, &anchor)
		if err != nil {
			return nil, old, err
		}
		inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
		if err == nil {
			err = a.webAnchorCurrent(anchor, h, d, inputs)
		}
		if err == nil {
			app, err = authorizeInputAppScope(policy, d.Platform, op, app, anchor.AppContext)
		}
		if err != nil {
			return nil, old, err
		}
		if a.WebViews == nil {
			return nil, old, errors.New("WEBVIEW_UNAVAILABLE")
		}
		wireParams["app"], auditPayload["app"] = app, app
		scope.guards = append(scope.guards, store.Doc{Kind: "web_native_anchor", ID: sourceID, Workspace: workspace, Expected: &revision, ReadOnly: true})
	}
	if RequiresObservation(op) {
		if sourceID == "" {
			return nil, old, &Error{Code: "OBSERVATION_REQUIRED", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		if _, e = a.Store.GetInWorkspace(ctx, "observation", sourceID, workspace, &obs); e != nil {
			return nil, old, e
		}
		end, e := strconv.ParseInt(obs.StudioMonotonicEnd, 10, 64)
		age := time.Since(a.start) - time.Duration(end)
		if e != nil || age < 0 || age > 5*time.Second || obs.StudioInstanceID != a.studioInstance || obs.DeviceID != d.DeviceID || obs.SessionID != d.SessionID || !matchesObservationOrigin(obs, d, hold) || !obs.AfterSettled {
			return nil, old, &Error{Code: "STALE_OBSERVATION", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}
		inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
		if err != nil {
			return nil, old, err
		}
		if obs.InputStateHash == "" || obs.InputStateHash != observedInputHash(h.OwnerID, d.DeviceID, inputs) {
			return nil, old, &Error{Code: "STALE_OBSERVATION", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
		}

		app, e = authorizeInputAppScope(policy, d.Platform, op, app, obs.AppContext)
		if e != nil {
			return nil, old, e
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
			return nil, old, &Error{Code: code, NotAdmitted: true, Settlement: "not_sent"}
		}
		node := resolved.Nodes[0]
		wireParams["selector"] = map[string]any{"nodeId": node.NodeID}
		targetGuard, e = uiselect.InputGuard(selector)
		if e != nil {
			return nil, old, e
		}
	}
	if d.NativeSequence >= 1<<53-1 {
		return nil, old, errors.New("NATIVE_SEQUENCE_EXHAUSTED")
	}
	d.NativeSequence++
	sequence := strconv.FormatInt(d.NativeSequence, 10)
	i := contracts.NativeInput{InputID: id, HoldID: h.HoldID, Sequence: sequence, SessionID: d.SessionID, CertaintyMode: cap.CertaintyMode, OwnerID: h.OwnerID, DeviceID: d.DeviceID, AttemptID: attempt, Epoch: h.Epoch, PayloadHash: hash, AuthoredRequestHash: requestHash, Operation: op, Payload: auditPayload, StudioState: "planned", Settlement: "not_sent", CreatedAt: store.Now()}
	scope.guards = append(scope.guards, store.Doc{Kind: "hold", ID: hold, Workspace: workspace, Expected: &holdRevision, ReadOnly: true}, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &deviceRevision, ReadOnly: true})
	n.scope = scope
	command := contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: id, SessionID: d.SessionID, Sequence: sequence, Operation: op, Params: wireParams, TargetGuard: targetGuard}
	if RequiresObservation(op) {
		command.Observation = contracts.NativeCaptureRef{CaptureSeq: obs.CaptureSeq, SessionID: obs.SessionID, AppContext: obs.AppContext, Viewport: obs.Viewport}
	}

	dispatch := &inputDispatch{admission: n, holder: h, device: d, input: i, command: command, anchor: anchor}
	if source, ok := a.providers[d.Platform].(providers.LifecycleSource); ok && nativeLifecycleOperation(op, params) {
		dispatch.lifecycle = source
		return dispatch, i, nil
	}
	return dispatch.persistLocked(ctx)
}

// The device state lane remains held across both FULL commits and live-call
// registration. Cancellation before producer entry settles only this reservation.
func (n *inputDispatch) persistLocked(ctx context.Context) (*inputDispatch, contracts.NativeInput, error) {
	a := n.admission.authority
	workspace, id, h, d, i := n.admission.workspace, n.input.InputID, n.holder, n.device, n.input
	attempt, hash, requestHash := n.admission.attempt, n.admission.payloadHash, n.admission.requestHash
	scope := n.admission.scope
	var e error
	if e = a.commitInputAdmission(ctx, &scope, d.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: i, CreateOnly: true}}, "input.updated", id); e != nil {
		if errors.Is(e, store.ErrConflict) {
			var raced contracts.NativeInput
			if _, readErr := a.Store.Get(ctx, "input", id, &raced); readErr == nil {
				if !sameInputRequest(raced, h, attempt, hash, requestHash) {
					return nil, raced, errors.New("INPUT_ID_CONFLICT")
				}
				if pending(raced) || raced.Settlement == "interrupted" {
					return nil, raced, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: raced.Settlement}
				}
				return nil, raced, nil
			}
			return nil, i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		if !a.cancelledAdmission(e) {
			a.poisoned.Store(true)
		}
		return nil, i, e
	}
	if e = ctx.Err(); e != nil {
		return nil, i, e
	}
	dispatch := i
	dispatch.StudioState = "dispatching"
	dispatch.Settlement = "running"
	nextDevice := d
	nextDevice.ActiveInputID = id
	if e = a.commitInputAdmission(ctx, &scope, d.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: dispatch}, {Kind: "device", ID: d.DeviceID, Value: nextDevice}}, "input.dispatching", id); e != nil {
		if errors.Is(e, store.ErrConflict) {
			return nil, i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		if a.cancelledAdmission(e) {
			return nil, i, e
		}
		a.poisoned.Store(true)
		return nil, dispatch, e
	}
	i = dispatch
	d = nextDevice
	if cancelled := ctx.Err(); cancelled != nil {
		// Commit may succeed while the caller is being cancelled. No provider
		// has been entered yet; durably settle this exact reservation as not sent
		// instead of leaving a running input or dispatching after cancellation.
		result, cancelErr := a.settleUnsentAdmission(ctx, workspace, i, d, cancelled)
		return nil, result, cancelErr
	}

	deadline := time.Now().Add(n.admission.budget)
	if outer, ok := ctx.Deadline(); ok && outer.Before(deadline) {
		deadline = outer
	}
	parent := context.WithoutCancel(ctx)
	if n.command.Operation == "act" {
		// Act cancellation ends its single native lifecycle. A written request
		// without a terminal response still follows the unknown/fence path.
		parent = ctx
	}
	nativeCtx, cancel := context.WithDeadline(parent, deadline)
	call := a.registerCall(d.DeviceID, id, cancel)
	n.input, n.device = i, d
	n.nativeCtx, n.cancel, n.call = nativeCtx, cancel, call
	return n, i, nil
}

func (n *inputDispatch) execute(ctx context.Context, settledState *store.InputState) (contracts.NativeInput, error) {
	a, provider := n.admission.authority, n.admission.provider
	nativeCtx, d, i, command, anchor := n.nativeCtx, n.device, n.input, n.command, n.anchor
	op := command.Operation
	var e error
	var receipt contracts.Receipt
	var reply contracts.NativeExecutionReply
	if op == "web.click" || op == "web.fill" || op == "web.scroll" {
		receipt, e = a.WebViews.Execute(nativeCtx, d, command, anchor)
	} else if i.CertaintyMode == "native_rpc" {
		reply, e = provider.Execute(nativeCtx, d, command)
		var transport *providers.TransportError
		var dial *net.OpError
		if d.Platform == "harmony" && nativeCtx.Err() == nil &&
			errors.As(e, &transport) && !transport.Written &&
			errors.As(e, &dial) && dial.Op == "dial" && errors.Is(e, syscall.ECONNREFUSED) {
			attached, reconnectErr := a.Reattach(nativeCtx, n.admission.workspace, d)
			if reconnectErr != nil {
				e = errors.Join(e, reconnectErr)
			} else if attached.ActiveInputID == i.InputID && attached.Control.Status == "connected" {
				reply, e = provider.Execute(nativeCtx, attached, command)
				n.device = attached
			}
		}
		if e != nil && op == "act" {
			reply, e = n.recoverActDelivery(nativeCtx, e)
		}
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
	return n.settle(ctx, reply, receipt, e, settledState)
}

func (n *inputDispatch) settle(ctx context.Context, reply contracts.NativeExecutionReply, receipt contracts.Receipt, e error, settledState *store.InputState) (contracts.NativeInput, error) {
	a := n.admission.authority
	workspace, id, h, d, i := n.admission.workspace, n.input.InputID, n.holder, n.device, n.input
	responseAt := store.Now()
	m := a.lane(d.DeviceID)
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
	} else if i.CertaintyMode == "native_rpc" {
		replyError := contracts.Validate("NativeExecutionReply", reply)
		if reply.RequestID != id || reply.SessionID != d.SessionID {
			replyError = errors.New("NATIVE_REPLY_IDENTITY_MISMATCH")
		}
		if replyError != nil {
			i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "reply", Causes: providers.FailureCodes(replyError)}
			return a.uncertainLocked(workspace, i)
		}
		i.Execution = reply
		i = actInputMetadata(i)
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
			uncertain, interrupted := a.uncertainLocked(workspace, i)
			if uncertain.Operation == "act" && uncertain.Execution.Act != nil {
				_, release, evidenceErr := a.retainActEvidence(context.WithoutCancel(ctx), workspace, uncertain, d, *reply.Act)
				release()
				if evidenceErr != nil {
					return uncertain, errors.Join(interrupted, &Error{Code: "ACT_EVIDENCE_FAILED", InputID: id, Settlement: uncertain.Settlement, Cause: evidenceErr})
				}
			}
			return uncertain, interrupted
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
	if e == nil && i.CertaintyMode == "native_rpc" && reply.Status != "rejected" {
		confirmControl(&current, d, responseAt, "native execution RPC returned")
	}
	if i.CertaintyMode == "native_rpc" && reply.Code == "NATIVE_SESSION_CHANGED" {
		current.Fenced = true
		current.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: responseAt, Basis: "executor session changed; this request was rejected before execution", SessionID: d.SessionID}
	}
	if err := a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: current}}, "input.settled", id, nil); err != nil {
		i.Diagnostic = contracts.NativeInputDiagnostic{Stage: "persist", Causes: providers.FailureCodes(err)}
		return a.uncertainLocked(workspace, i)
	}
	if i.Operation == "act" && i.Execution.Act != nil {
		_, release, err := a.retainActEvidence(context.WithoutCancel(ctx), workspace, i, d, *reply.Act)
		defer release()
		if err != nil {
			return i, &Error{Code: "ACT_EVIDENCE_FAILED", InputID: id, Settlement: i.Settlement, Cause: err}
		}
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
