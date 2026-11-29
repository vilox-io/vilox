package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// The original interrupted input stays immutable. Only a validated terminal
// reply from its exact SDK bridge can supply this separate recovery proof.
type sdkReconciliationRecord struct {
	OriginalHash string    `json:"originalHash"`
	CheckedAt    string    `json:"checkedAt"`
	Receipt      sdkResult `json:"receipt"`
}

func originalSDKCommand(input contracts.NativeInput) (SDKCommand, string, error) {
	invalid := errors.New("APP_SDK_RECONCILIATION_ORIGINAL_INVALID")
	if input.CertaintyMode != "app_sdk" || input.Operation != "app_sdk" || input.InputID == "" {
		return SDKCommand{}, "", invalid
	}
	payload, ok := input.Payload.(map[string]any)
	if !ok {
		return SDKCommand{}, "", invalid
	}
	app, ok := payload["app"].(string)
	if !ok || app == "" {
		return SDKCommand{}, "", invalid
	}
	frozen, ok := payload["payload"].(map[string]any)
	if !ok || frozen == nil {
		return SDKCommand{}, "", invalid
	}
	for _, key := range []string{"sessionId", "pluginId", "manifestHash", "sdkSessionId", "tool"} {
		if value, ok := frozen[key].(string); !ok || value == "" {
			return SDKCommand{}, "", invalid
		}
	}
	identity, err := json.Marshal(map[string]any{"operation": "app_sdk", "app": app, "payload": frozen})
	if err != nil || digest.Hash(identity) != input.PayloadHash {
		return SDKCommand{}, "", invalid
	}
	original, err := json.Marshal(input)
	if err != nil {
		return SDKCommand{}, "", err
	}
	return SDKCommand{RequestID: input.InputID, NativeSessionID: input.SessionID, DeviceID: input.DeviceID, App: app, PayloadHash: input.PayloadHash, Payload: frozen}, digest.Hash(original), nil
}

func validSDKReconciliation(input contracts.NativeInput, record sdkReconciliationRecord) bool {
	command, hash, err := originalSDKCommand(input)
	return err == nil && record.OriginalHash == hash && record.CheckedAt != "" &&
		record.Receipt.InputID == input.InputID && record.Receipt.PayloadHash == input.PayloadHash &&
		sdkProofMatches(command, record.Receipt.Proof)
}

func sdkReconciliationValue(input contracts.NativeInput, record sdkReconciliationRecord) contracts.AppSDKReconciliation {
	return contracts.AppSDKReconciliation{Input: input, SdkSessionID: record.Receipt.Proof.SDKSessionID,
		Status: "resolved", CheckedAt: record.CheckedAt, Result: record.Receipt.Result, ErrorCode: record.Receipt.Proof.Failure}
}

func (a *Authority) sdkReleaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	if !sdkUnresolved(input) {
		return false
	}
	if a.sdkRetired(ctx, input) {
		return true
	}
	var holder contracts.Hold
	if _, err := a.Store.Get(ctx, "hold", input.HoldID, &holder); err != nil {
		return false
	}
	var record sdkReconciliationRecord
	_, err := a.Store.GetInWorkspace(ctx, "app_sdk_reconciliation", input.InputID, holder.WorkspaceID, &record)
	return err == nil && validSDKReconciliation(input, record)
}

// ReconcileSDK only asks for a saved reply. The query callback must never
// reconnect to the App or invoke the original tool, even when no reply exists.
func (a *Authority) ReconcileSDK(ctx context.Context, workspace, principalID, id string, query SDKDispatch) (contracts.AppSDKReconciliation, error) {
	var input contracts.NativeInput
	var empty contracts.AppSDKReconciliation
	if _, err := a.Store.GetInWorkspace(ctx, "input", id, workspace, &input); err != nil {
		return empty, err
	}
	if input.Settlement != "interrupted" || input.StudioState != "dispatching" || !sdkUnresolved(input) {
		return empty, errors.New("APP_SDK_RECONCILIATION_NOT_REQUIRED")
	}
	command, hash, err := originalSDKCommand(input)
	if err != nil {
		return empty, err
	}
	var holder contracts.Hold
	if _, err = a.Store.GetInWorkspace(ctx, "hold", input.HoldID, workspace, &holder); err != nil {
		return empty, err
	}
	if _, err = a.authorizeInputReconciliation(ctx, workspace, principalID, input, holder); err != nil {
		return empty, err
	}
	unknown := contracts.AppSDKReconciliation{Input: input, SdkSessionID: command.Payload["sdkSessionId"].(string), Status: "unknown", CheckedAt: store.Now(), ErrorCode: "APP_SDK_UNCONFIRMED"}
	var record sdkReconciliationRecord
	_, err = a.Store.GetInWorkspace(ctx, "app_sdk_reconciliation", id, workspace, &record)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return unknown, err
	}
	if err == nil && !validSDKReconciliation(input, record) {
		return unknown, errors.New("APP_SDK_RECONCILIATION_IDENTITY_MISMATCH")
	}
	if errors.Is(err, store.ErrNotFound) {
		if query == nil {
			return unknown, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
		}
		reply, err := query(ctx, command)
		if err != nil {
			return unknown, err
		}
		if !reply.Written || !sdkProofMatches(command, reply.Proof) {
			return unknown, nil
		}
		record = sdkReconciliationRecord{OriginalHash: hash, CheckedAt: store.Now(), Receipt: sdkResult{InputID: id, PayloadHash: input.PayloadHash, Proof: reply.Proof, Result: reply.Result}}
	}
	lane := a.lane(input.DeviceID)
	if err = lane.LockContext(ctx); err != nil {
		return unknown, err
	}
	defer lane.Unlock()
	if err = a.persistSDKReconciliationLocked(ctx, workspace, principalID, input, record); err != nil {
		return unknown, err
	}
	// Concurrent readers may have published the original terminal proof first.
	// Return the durable winner, rather than this caller's later observation.
	if _, err = a.Store.GetInWorkspace(ctx, "app_sdk_reconciliation", id, workspace, &record); err != nil {
		return unknown, err
	}
	return sdkReconciliationValue(input, record), nil
}

func (a *Authority) persistSDKReconciliationLocked(ctx context.Context, workspace, principalID string, input contracts.NativeInput, record sdkReconciliationRecord) error {
	var original contracts.NativeInput
	ir, err := a.Store.GetInWorkspace(ctx, "input", input.InputID, workspace, &original)
	if err != nil {
		return err
	}
	if !validSDKReconciliation(original, record) {
		return errors.New("APP_SDK_RECONCILIATION_IDENTITY_CHANGED")
	}
	var holder contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", input.HoldID, workspace, &holder)
	if err != nil {
		return err
	}
	guards, err := a.authorizeInputReconciliation(ctx, workspace, principalID, original, holder)
	if err != nil {
		return err
	}
	var old sdkReconciliationRecord
	rr, err := a.Store.GetInWorkspace(ctx, "app_sdk_reconciliation", input.InputID, workspace, &old)
	proof := store.Doc{Kind: "app_sdk_reconciliation", ID: input.InputID, Workspace: workspace, Value: record}
	switch {
	case errors.Is(err, store.ErrNotFound):
		proof.CreateOnly = true
	case err != nil:
		return err
	default:
		if !validSDKReconciliation(original, old) {
			return errors.New("APP_SDK_RECONCILIATION_IDENTITY_MISMATCH")
		}
		// A later query cannot replace the first valid terminal reply.
		record, proof.Value, proof.Expected = old, old, &rr
	}
	var current contracts.Device
	dr, err := a.Store.Get(ctx, "device", input.DeviceID, &current)
	if err != nil {
		return err
	}
	docs := []store.Doc{proof, {Kind: "input", ID: original.InputID, Workspace: workspace, Expected: &ir, ReadOnly: true},
		{Kind: "hold", ID: holder.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true},
		{Kind: "device", ID: current.DeviceID, Expected: &dr, ReadOnly: true}}
	docs = append(docs, guards...)
	a.mu.Lock()
	live := a.live[input.DeviceID][input.InputID] != nil
	a.mu.Unlock()
	mayRelease := !live && original.Settlement == "interrupted" && current.Fenced && current.ActiveInputID == input.InputID &&
		current.HoldID == input.HoldID && current.SessionID == input.SessionID && current.Epoch == input.Epoch &&
		holder.State == "active" && holder.SessionID == input.SessionID && holder.Epoch == input.Epoch
	var closure contracts.ResourceClosure
	_, closureErr := a.Store.Get(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), &closure)
	if closureErr == nil {
		mayRelease = false
	} else if !errors.Is(closureErr, store.ErrNotFound) {
		return closureErr
	}
	if mayRelease {
		rows, err := a.Store.SessionInputs(ctx, workspace, input.DeviceID, input.SessionID)
		if err != nil {
			return err
		}
		for _, raw := range rows {
			var other contracts.NativeInput
			if err := contracts.DecodeJSON(raw, &other); err != nil {
				return err
			}
			if other.InputID != input.InputID && (pending(other) || other.Settlement == "interrupted") && !a.releaseResolved(ctx, other) {
				mayRelease = false
				break
			}
		}
	}
	if mayRelease {
		current.Fenced, current.ActiveInputID = false, ""
		// A saved SDK receipt proves only that invocation, not native channel
		// health. Keep the existing control observation and its original time.
		docs[3] = store.Doc{Kind: "device", ID: current.DeviceID, Value: current, Expected: &dr}
	}
	return a.Store.Batch(ctx, docs, "input.sdk_reconciled", input.InputID, sdkReconciliationValue(original, record))
}
