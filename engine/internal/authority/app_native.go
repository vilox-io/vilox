package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// A management operation may own the existing native input source instead of
// a host tool process. The management Hold remains its only device owner.
type appNativeSource struct {
	InputID   string `json:"inputId"`
	Operation string `json:"operation"`
}

func (a *Authority) selectNativeAppSource(ctx context.Context, workspace string, d contracts.Device, request providers.AppRequest) (*appNativeSource, error) {
	if workspace == "" || d.PreparationID == "" || d.SessionID == "" || d.Readiness["program"].Status != "ready" {
		return nil, nil
	}
	declared, ok := a.providers[d.Platform].(providers.PreparedAppLifecycle)
	if !ok || (request.Action != "launch" && request.Action != "terminate") {
		return nil, nil
	}
	operation, err := declared.PreparedAppLifecycle(d, request.Action)
	if err != nil {
		return nil, err
	}
	capability, ok := d.Capabilities[operation]
	if !ok || capability.Status != "available" || capability.CertaintyMode != "native_rpc" {
		return nil, errors.New("APP_NATIVE_LIFECYCLE_UNAVAILABLE")
	}
	policy, _, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	if err = a.requirePreparedAppScope(ctx, d, policy); err != nil {
		return nil, err
	}
	if request.AppID != policy.Apps[d.Platform] && !containsString(policy.AllowedApps[d.Platform], request.AppID) {
		return nil, errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	return &appNativeSource{Operation: operation}, nil
}

// This policy is tied to the exact admitted management operation. It is never
// used by a Run or by a caller-supplied manual input to widen lifecycle scope.
func (a *Authority) managementAppInputPolicy(ctx context.Context, workspace, id, operation, app string, holder contracts.Hold, d contracts.Device) (*contracts.AppOperation, int64, error) {
	if holder.OwnerKind != "management" {
		return nil, 0, nil
	}
	var op contracts.AppOperation
	revision, err := a.Store.GetInWorkspace(ctx, "app_operation", holder.OwnerID, workspace, &op)
	if err != nil {
		return nil, 0, err
	}
	source, err := a.appSource(ctx, op)
	if err != nil {
		return nil, 0, err
	}
	if source.Native == nil || source.Native.InputID != id || source.Native.Operation != operation || op.AppID != app || op.HoldID != holder.HoldID || op.DeviceID != d.DeviceID || op.State != "dispatching" || !sameRecoveryGeneration(source.Binding.Spec.Device, d) {
		return nil, 0, errors.New("APP_NATIVE_INPUT_OWNER_CHANGED")
	}
	return &op, revision, nil
}

func authorizeManagementApp(policy contracts.Workspace, platform, app string) error {
	if app == "" || app != policy.Apps[platform] && !containsString(policy.AllowedApps[platform], app) {
		return errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	return nil
}

func (a *Authority) executeNativeAppOperation(ctx context.Context, op contracts.AppOperation, source appSourceRecord) error {
	// This intent is published before entering the existing native admission. An
	// Engine restart may query its input; it must never repeat this call.
	lane := a.lane(op.DeviceID)
	lane.Lock()
	var revision int64
	revision, err := a.Store.GetInWorkspace(ctx, "app_operation", op.OperationID, op.WorkspaceID, &op)
	if err == nil && op.State != "preparing" {
		err = errors.New("APP_OPERATION_STATE_CHANGED")
	}
	if err == nil {
		op.State, op.UpdatedAt = "dispatching", store.Now()
		err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_operation", ID: op.OperationID, Workspace: op.WorkspaceID, Value: op, Expected: &revision}}, "device.app_dispatching", op.OperationID, nil)
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	input, inputErr := a.Input(ctx, op.WorkspaceID, op.HoldID, "", source.Native.InputID, source.Native.Operation, map[string]any{"app": op.AppID}, "")
	if input.InputID == "" {
		// No input was admitted. This original source has no native producer to
		// await; a failed journal read is not silently classified as no dispatch.
		if inputErr == nil {
			inputErr = errors.New("APP_NATIVE_INPUT_NOT_RECORDED")
		}
		_, err = a.settleAppOperation(op, "", providers.RejectApp(inputErr))
		return err
	}
	_, err = a.reconcileNativeApp(ctx, op, source)
	return err
}

func (a *Authority) reconcileNativeApp(ctx context.Context, op contracts.AppOperation, source appSourceRecord) (contracts.AppOperation, error) {
	var input contracts.NativeInput
	_, err := a.Store.GetInWorkspace(ctx, "input", source.Native.InputID, op.WorkspaceID, &input)
	if errors.Is(err, store.ErrNotFound) {
		return a.settleAppOperation(op, "", providers.RejectApp(errors.New("APP_NATIVE_INPUT_NOT_DISPATCHED")))
	}
	if err != nil {
		return op, err
	}
	if input.HoldID != op.HoldID || input.OwnerID != op.OperationID || input.DeviceID != op.DeviceID || input.Operation != source.Native.Operation || input.SessionID != source.Binding.Spec.Device.SessionID {
		return op, errors.New("APP_NATIVE_INPUT_OWNER_CHANGED")
	}
	result := appsource.Result{At: input.FinishedAt, ErrorCode: input.ErrorCode}
	if result.At == "" {
		result.At = input.CreatedAt
	}
	retirement := false
	switch input.Settlement {
	case "settled_ok", "settled_error", "rejected_before_effect":
		result.Outcome = input.Settlement
	case "not_sent":
		result.Outcome = "rejected_before_effect"
	case "interrupted":
		if !a.releaseResolved(ctx, input) {
			stored, settleErr := a.settleAppOperation(op, "", errors.New("APP_NATIVE_INPUT_UNCONFIRMED"))
			if settleErr != nil {
				return stored, settleErr
			}
			return stored, errors.New("APP_NATIVE_SESSION_RETIREMENT_REQUIRED")
		}
		result.Outcome, retirement = "retired_effects_unknown", true
	default:
		return op, errors.New("APP_NATIVE_INPUT_UNCONFIRMED")
	}
	result.Proof, err = a.nativeAppInputProof(ctx, input, retirement)
	if err != nil {
		return op, err
	}
	return a.applyAppResolution(ctx, op, source, result, retirement)
}

func (a *Authority) nativeAppInputProof(ctx context.Context, input contracts.NativeInput, retired bool) (string, error) {
	proof := struct {
		Input      contracts.NativeInput      `json:"input"`
		Retirement *contracts.ResourceClosure `json:"retirement,omitempty"`
	}{Input: input}
	if retired {
		var closed contracts.ResourceClosure
		_, err := a.Store.Get(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), &closed)
		if err != nil {
			return "", err
		}
		if !nativeSessionClosed(closed, input.DeviceID, input.SessionID) {
			return "", errors.New("APP_NATIVE_SESSION_RETIREMENT_REQUIRED")
		}
		proof.Retirement = &closed
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return "", err
	}
	return "native-input:" + input.InputID + ":" + digest.Hash(raw), nil
}
