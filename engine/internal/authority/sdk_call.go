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
	if a.poisoned.Load() {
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
	_, checkedHold, _, err := a.sdkScope(ctx, workspace, hold, attempt, app)
	if err != nil {
		return contracts.NativeInput{}, nil, err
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
	err = func() error {
		if err := lane.LockContext(ctx); err != nil {
			return err
		}
		defer lane.Unlock()
		_, e := a.Store.GetInWorkspace(ctx, "hold", hold, workspace, &h)
		if e != nil {
			return e
		}
		_, e = a.Store.Get(ctx, "device", h.DeviceID, &device)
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
		if h.State != "active" || device.HoldID != hold || device.ActiveInputID != "" {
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
		if e = a.commitInputAdmission(ctx, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: input, CreateOnly: true}}, "input.updated", id); e != nil {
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
		if e = a.commitInputAdmission(ctx, []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: next}, {Kind: "device", ID: device.DeviceID, Value: device}}, "input.dispatching", id); e != nil {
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
	return a.settleSDK(workspace, input, command, reply, dispatchErr)
}

func (a *Authority) settleSDK(workspace string, input contracts.NativeInput, command SDKCommand, reply SDKReply, cause error) (contracts.NativeInput, any, error) {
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
		value, e := a.sdkStoredResult(ctx, workspace, recorded)
		return recorded, value, e
	}
	input = recorded
	input.FinishedAt = store.Now()
	interrupted := func() (contracts.NativeInput, any, error) {
		unknown, e := a.uncertainLocked(workspace, input)
		return unknown, nil, e
	}
	var current contracts.Device
	dr, err := a.Store.Get(ctx, "device", input.DeviceID, &current)
	if err != nil {
		return interrupted()
	}
	if current.ActiveInputID != input.InputID {
		return interrupted()
	}
	docs := []store.Doc{}
	if !reply.Written {
		input.Settlement = "not_sent"
		input.ErrorCode = "APP_SDK_NOT_DISPATCHED"
	} else {
		if cause != nil || !sdkProofMatches(command, reply.Proof) {
			return interrupted()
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
	docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Value: input, Expected: &ir}, store.Doc{Kind: "device", ID: current.DeviceID, Value: current, Expected: &dr})
	if err = a.Store.Batch(ctx, docs, "input.settled", input.InputID, nil); err != nil {
		return interrupted()
	}
	if input.Settlement == "not_sent" {
		return input, nil, &Error{Code: input.ErrorCode, InputID: input.InputID, Settlement: input.Settlement, NotAdmitted: true, Cause: cause}
	}
	return input, reply.Result, nil
}

// SDKScope proves a current read-only scope. Stream creation must CAS its
// exact hold; a later mutation still passes the independent SDKCall barriers.
func (a *Authority) SDKScope(ctx context.Context, workspace, hold, attempt, app string) (contracts.Device, contracts.Hold, error) {
	d, h, _, err := a.sdkScope(ctx, workspace, hold, attempt, app)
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
	if h.State != "active" || d.HoldID != h.HoldID || d.SessionID == "" {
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
	_, err = authorizeInputAppScope(scope.workspace, d.Platform, d.Kind, "act", app, "")
	return d, h, scope, err
}
