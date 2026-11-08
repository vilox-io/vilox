package authority

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// SDKDispatch is core-only. The extension bridge validates its actual App
// transport before producing a proof; socket closure never means completion.
type SDKDispatch func(context.Context, SDKCommand) (SDKReply, error)

var errSDKInputExists = errors.New("APP_SDK_INPUT_ALREADY_EXISTS")

type SDKCommand struct {
	RequestID       string         `json:"requestId"`
	NativeSessionID string         `json:"nativeSessionId"`
	DeviceID        string         `json:"deviceId"`
	App             string         `json:"app"`
	PayloadHash     string         `json:"payloadHash"`
	Payload         map[string]any `json:"payload"`
}
type SDKProof struct {
	RequestID       string `json:"requestId"`
	NativeSessionID string `json:"nativeSessionId"`
	PluginID        string `json:"pluginId"`
	ManifestHash    string `json:"manifestHash"`
	SDKSessionID    string `json:"sdkSessionId"`
	Tool            string `json:"tool"`
	PayloadHash     string `json:"payloadHash"`
	Status          string `json:"status"`
	Effect          string `json:"effect"`
	Failure         string `json:"failure,omitempty"`
}
type SDKReply struct {
	Written bool
	Proof   SDKProof
	Result  any
}
type sdkResult struct {
	InputID     string   `json:"inputId"`
	PayloadHash string   `json:"payloadHash"`
	Proof       SDKProof `json:"proof"`
	Result      any      `json:"result"`
}

func sdkUnresolved(input contracts.NativeInput) bool {
	return input.CertaintyMode == "app_sdk" && (pending(input) || input.Settlement == "interrupted")
}
func (a *Authority) sdkStoredResult(ctx context.Context, workspace string, input contracts.NativeInput) (any, error) {
	if input.Settlement == "not_sent" {
		return nil, nil
	}
	var record sdkResult
	_, err := a.Store.GetInWorkspace(ctx, "app_sdk_result", input.InputID, workspace, &record)
	if err != nil {
		return nil, err
	}
	if record.InputID != input.InputID || record.PayloadHash != input.PayloadHash {
		return nil, errors.New("APP_SDK_RESULT_IDENTITY_MISMATCH")
	}
	return record.Result, nil
}
func sdkProofMatches(command SDKCommand, proof SDKProof) bool {
	if proof.RequestID != command.RequestID || proof.NativeSessionID != command.NativeSessionID || proof.PayloadHash != command.PayloadHash || proof.PluginID != command.Payload["pluginId"] || proof.ManifestHash != command.Payload["manifestHash"] || proof.SDKSessionID != command.Payload["sdkSessionId"] || proof.Tool != command.Payload["tool"] {
		return false
	}
	if proof.Effect != "applied" && proof.Effect != "not_applied" {
		return false
	}
	switch proof.Status {
	case "completed":
		return proof.Failure == ""
	case "failed":
		return proof.Failure != ""
	case "rejected":
		return proof.Effect == "not_applied" && proof.Failure != ""
	}
	return false
}

// SDKCall shares the native input ledger, device owner and both FULL barriers.
// Its result proof has its own certainty domain; it never impersonates Act or
// a platform tool receipt. A repeated ID only reads its original result.
func (a *Authority) SDKCall(ctx context.Context, workspace, hold, attempt, id, app string, payload map[string]any, dispatch SDKDispatch) (contracts.NativeInput, any, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.NativeInput{}, nil, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return contracts.NativeInput{}, nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return contracts.NativeInput{}, nil, err
	}
	var frozen map[string]any
	if err = contracts.DecodeJSON(raw, &frozen); err != nil {
		return contracts.NativeInput{}, nil, err
	}
	identity, err := json.Marshal(map[string]any{"operation": "app_sdk", "app": app, "payload": frozen})
	if err != nil {
		return contracts.NativeInput{}, nil, err
	}
	hash := digest.Hash(identity)
	lane := a.lane(h.DeviceID)
	query := func() (contracts.NativeInput, bool, error) {
		if e := lane.LockContext(ctx); e != nil {
			return contracts.NativeInput{}, false, e
		}
		defer lane.Unlock()
		var old contracts.NativeInput
		_, e := a.Store.Get(ctx, "input", id, &old)
		if errors.Is(e, store.ErrNotFound) {
			return old, false, nil
		}
		if e != nil {
			return old, false, e
		}
		if old.CertaintyMode != "app_sdk" || old.Operation != "app_sdk" || !sameInputRequest(old, h, attempt, hash, "") {
			return old, true, errors.New("INPUT_ID_CONFLICT")
		}
		return old, true, nil
	}
	old, exists, err := query()
	if err != nil {
		return old, nil, err
	}
	if exists {
		if sdkUnresolved(old) {
			return old, nil, &Error{Code: "APP_SDK_UNCONFIRMED", InputID: id, Settlement: old.Settlement}
		}
		value, e := a.sdkStoredResult(ctx, workspace, old)
		return old, value, e
	}
	if id == "" || app == "" || dispatch == nil {
		return contracts.NativeInput{}, nil, errors.New("APP_SDK_REQUEST_INVALID")
	}
	for _, key := range []string{"pluginId", "manifestHash", "sdkSessionId", "tool"} {
		if value, ok := frozen[key].(string); !ok || value == "" {
			return contracts.NativeInput{}, nil, errors.New("APP_SDK_REQUEST_INVALID")
		}
	}
	preview, checkedHold, scope, err := a.sdkScope(ctx, workspace, hold, attempt, app)
	if err != nil {
		return contracts.NativeInput{}, nil, err
	}
	if !sameSDKHold(h, checkedHold) {
		return contracts.NativeInput{}, nil, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	h = checkedHold
	release, err := a.nativeTurn(ctx, h.DeviceID)
	if err != nil {
		return contracts.NativeInput{}, nil, err
	}
	defer release()
	var input contracts.NativeInput
	var device contracts.Device
	var command SDKCommand
	var call *liveCall
	var callCtx context.Context
	var cancel context.CancelFunc
	barrierFailed := false
	expectedHold := h
	err = func() error {
		if err := lane.LockContext(ctx); err != nil {
			return err
		}
		defer lane.Unlock()
		hr, e := a.Store.GetInWorkspace(ctx, "hold", hold, workspace, &h)
		if e != nil {
			return e
		}
		dr, e := a.Store.Get(ctx, "device", h.DeviceID, &device)
		if e != nil {
			return e
		}
		// An ID may have appeared while this call waited for its one device lane.
		var raced contracts.NativeInput
		if _, e = a.Store.Get(ctx, "input", id, &raced); e == nil {
			input = raced
			return errSDKInputExists
		} else if !errors.Is(e, store.ErrNotFound) {
			return e
		}
		if h.State != "active" || !sameSDKHold(h, expectedHold) || device.HoldID != hold || device.Epoch != h.Epoch || device.Fenced || device.ActiveInputID != "" || !sameControlConnection(preview, device) {
			return &Error{Code: "INPUT_FENCED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		if e = RequireControl(device); e != nil {
			return e
		}
		if device.NativeSequence >= 1<<53-1 {
			return errors.New("NATIVE_SEQUENCE_EXHAUSTED")
		}
		device.NativeSequence++
		input = contracts.NativeInput{InputID: id, HoldID: hold, OwnerID: h.OwnerID, DeviceID: h.DeviceID, AttemptID: attempt, Epoch: h.Epoch, PayloadHash: hash, Operation: "app_sdk", Payload: map[string]any{"app": app, "payload": frozen}, StudioState: "planned", Settlement: "not_sent", CreatedAt: store.Now(), CertaintyMode: "app_sdk", Sequence: strconv.FormatInt(device.NativeSequence, 10), SessionID: device.SessionID}
		scope.guards = append(scope.guards, store.Doc{Kind: "hold", ID: hold, Workspace: workspace, Expected: &hr, ReadOnly: true}, store.Doc{Kind: "device", ID: device.DeviceID, Expected: &dr, ReadOnly: true})
		if e = a.commitInputAdmission(ctx, &scope, device.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: input, CreateOnly: true}}, "input.updated", id); e != nil {
			barrierFailed = true
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		next := input
		next.StudioState = "dispatching"
		next.Settlement = "running"
		device.ActiveInputID = id
		if e = a.commitInputAdmission(ctx, &scope, device.DeviceID, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: next}, {Kind: "device", ID: device.DeviceID, Value: device}}, "input.dispatching", id); e != nil {
			barrierFailed = true
			return e
		}
		input = next
		callCtx, cancel = context.WithCancel(ctx)
		call = a.registerCall(device.DeviceID, id, cancel)
		call.Lifecycle = true
		command = SDKCommand{RequestID: id, NativeSessionID: device.SessionID, DeviceID: device.DeviceID, App: app, PayloadHash: hash, Payload: frozen}
		return nil
	}()
	if err != nil {
		if errors.Is(err, errSDKInputExists) {
			previous, present, e := query()
			if e != nil {
				return previous, nil, e
			}
			if present {
				if sdkUnresolved(previous) {
					return previous, nil, &Error{Code: "APP_SDK_UNCONFIRMED", InputID: id, Settlement: previous.Settlement}
				}
				value, e := a.sdkStoredResult(ctx, workspace, previous)
				return previous, value, e
			}
		}
		if errors.Is(err, store.ErrConflict) {
			return input, nil, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		if barrierFailed && !a.cancelledAdmission(err) {
			a.poisoned.Store(true)
		}
		return input, nil, err
	}
	defer a.finishCall(device.DeviceID, id, call)
	defer cancel()
	reply := SDKReply{}
	dispatchErr := callCtx.Err()
	if dispatchErr == nil {
		reply, dispatchErr = dispatch(callCtx, command)
	}
	return a.settleSDK(workspace, h, device, input, command, reply, dispatchErr)
}

func (a *Authority) settleSDK(workspace string, holder contracts.Hold, expected contracts.Device, input contracts.NativeInput, command SDKCommand, reply SDKReply, cause error) (contracts.NativeInput, any, error) {
	ctx := context.Background()
	lane := a.lane(input.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	var recorded contracts.NativeInput
	ir, err := a.Store.GetInWorkspace(ctx, "input", input.InputID, workspace, &recorded)
	if err != nil {
		return input, nil, err
	}
	if recorded.Settlement != "running" {
		if sdkUnresolved(recorded) {
			return recorded, nil, &Error{Code: "APP_SDK_UNCONFIRMED", InputID: input.InputID, Settlement: recorded.Settlement}
		}
		value, e := a.sdkStoredResult(ctx, workspace, recorded)
		return recorded, value, e
	}
	input = recorded
	input.FinishedAt = store.Now()
	uncertain := func() (contracts.NativeInput, any, error) {
		input.ErrorCode = "APP_SDK_UNCONFIRMED"
		unknown, e := a.uncertainLocked(workspace, input)
		return unknown, nil, &Error{Code: "APP_SDK_UNCONFIRMED", InputID: input.InputID, Settlement: unknown.Settlement, Cause: e}
	}
	var current contracts.Device
	dr, err := a.Store.Get(ctx, "device", input.DeviceID, &current)
	if err != nil {
		return uncertain()
	}
	var hold contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", holder.HoldID, workspace, &hold)
	if err != nil {
		return uncertain()
	}
	if !sameControlConnection(expected, current) || current.HoldID != holder.HoldID || current.Epoch != input.Epoch || !sameSDKHold(hold, holder) || current.ActiveInputID != input.InputID {
		return uncertain()
	}
	docs := []store.Doc{}
	if !reply.Written {
		input.Settlement = "not_sent"
		input.ErrorCode = "APP_SDK_NOT_DISPATCHED"
	} else {
		if cause != nil || !sdkProofMatches(command, reply.Proof) {
			return uncertain()
		}
		input.ErrorCode = reply.Proof.Failure
		input.Partial = reply.Proof.Effect == "applied" && reply.Proof.Status != "completed"
		switch reply.Proof.Status {
		case "completed":
			input.Settlement = "settled_ok"
		case "failed":
			input.Settlement = "settled_error"
		case "rejected":
			input.Settlement = "rejected_before_effect"
		}
		record := sdkResult{InputID: input.InputID, PayloadHash: input.PayloadHash, Proof: reply.Proof, Result: reply.Result}
		docs = append(docs, store.Doc{Kind: "app_sdk_result", ID: input.InputID, Workspace: workspace, Value: record, CreateOnly: true})
	}
	current.ActiveInputID = ""
	docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Value: input, Expected: &ir}, store.Doc{Kind: "device", ID: current.DeviceID, Value: current, Expected: &dr}, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true})
	if err = a.Store.Batch(ctx, docs, "input.settled", input.InputID, nil); err != nil {
		return uncertain()
	}
	if input.Settlement == "not_sent" {
		return input, nil, &Error{Code: input.ErrorCode, InputID: input.InputID, Settlement: input.Settlement, NotAdmitted: true, Cause: cause}
	}
	return input, reply.Result, nil
}

func (a *Authority) sdkSessionUnresolved(ctx context.Context, workspace string, d contracts.Device) (bool, error) {
	if d.ActiveInputID != "" {
		var input contracts.NativeInput
		_, err := a.Store.GetInWorkspace(ctx, "input", d.ActiveInputID, workspace, &input)
		if err != nil {
			return true, err
		}
		if input.DeviceID == d.DeviceID && sdkUnresolved(input) && !a.sdkReleaseResolved(ctx, input) {
			return true, nil
		}
	}
	rows, err := a.Store.SessionInputs(ctx, workspace, d.DeviceID, d.SessionID)
	if err != nil {
		return true, err
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err = contracts.DecodeJSON(raw, &input); err != nil {
			return true, err
		}
		if sdkUnresolved(input) && !a.sdkReleaseResolved(ctx, input) {
			return true, nil
		}
	}
	return false, nil
}

func sameSDKHold(a, b contracts.Hold) bool {
	return a.HoldID == b.HoldID && a.OwnerID == b.OwnerID && a.PrincipalID == b.PrincipalID && a.OwnerKind == b.OwnerKind && a.Epoch == b.Epoch && a.DeviceID == b.DeviceID && a.WorkspaceID == b.WorkspaceID
}

// SDKScope proves a current read-only scope. Stream creation must CAS its
// exact hold; a later mutation still passes the independent SDKCall barriers.
func (a *Authority) SDKScope(ctx context.Context, workspace, hold, attempt, app string) (contracts.Device, contracts.Hold, error) {
	d, h, _, err := a.sdkScope(ctx, workspace, hold, attempt, app)
	if err != nil {
		return d, h, err
	}
	if _, recording := ctx.Value(recordingAdmissionKey{}).(recordingAdmission); !recording {
		return d, h, nil
	}
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", d.DeviceID, &current)
	if err != nil {
		return d, h, err
	}
	if current.HoldID != d.HoldID || current.Epoch != d.Epoch || current.SessionID != d.SessionID || current.Platform != d.Platform || current.Fenced {
		return d, h, store.ErrConflict
	}
	guards := []store.Doc{{Kind: "device", ID: d.DeviceID, Expected: &revision, ReadOnly: true}}
	guard, err := a.recordingInputGuard(ctx, workspace, d.DeviceID, guards)
	if err != nil {
		return d, h, err
	}
	guards = append(guards, *guard)
	// This read admission shares Stop's exact recording revision. It does not
	// create a mutation input or claim that a remote SDK function completed.
	err = a.Store.Batch(ctx, guards, "", "", nil)
	return d, h, err
}
func (a *Authority) sdkScope(ctx context.Context, workspace, hold, attempt, app string) (contracts.Device, contracts.Hold, inputScope, error) {
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return contracts.Device{}, h, inputScope{}, err
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return d, h, inputScope{}, err
	}
	if h.State != "active" || d.Fenced || d.HoldID != h.HoldID || d.Epoch != h.Epoch || d.SessionID == "" {
		return d, h, inputScope{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	d, err = a.ConfirmControl(ctx, d)
	if err != nil {
		return d, h, inputScope{}, err
	}
	scope, err := a.inputPolicy(ctx, workspace, attempt, h)
	if err != nil {
		return d, h, scope, err
	}
	// The explicit App rule is shared with Act; no native proof is synthesized.
	_, err = authorizeInputAppScope(scope.workspace, d.Platform, "act", app, "")
	return d, h, scope, err
}
