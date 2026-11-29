package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// sdkRetirementRecord is a human release decision for an interrupted SDK write
// whose exact bridge and device stream have already retired. The original input
// remains interrupted/unknown; this record releases only local ownership.
type sdkRetirementRecord struct {
	InputID           string `json:"inputId"`
	OriginalHash      string `json:"originalHash"`
	SDKSessionID      string `json:"sdkSessionId"`
	SessionClosureRef string `json:"sessionClosureRef"`
	PrincipalID       string `json:"principalId"`
	At                string `json:"at"`
	Reason            string `json:"reason"`
}

func sdkRetirementIdentity(input contracts.NativeInput, sessionID, closureRef string) (sdkRetirementRecord, error) {
	_, originalHash, err := originalSDKCommand(input)
	if err != nil {
		return sdkRetirementRecord{}, err
	}
	return sdkRetirementRecord{
		InputID:           input.InputID,
		OriginalHash:      originalHash,
		SDKSessionID:      sessionID,
		SessionClosureRef: closureRef,
		Reason:            "EFFECTS_UNKNOWN_SOURCE_RETIRED",
	}, nil
}

// retireUnknownSDKInputLocked runs under the exact device lane. It accepts only
// the authored SDK write whose own manager session and device stream are
// already closed through their recorded producer proofs. It never retries the
// original tool call and never changes its interrupted settlement.
func (a *Authority) retireUnknownSDKInputLocked(
	ctx context.Context,
	workspace string,
	holder contracts.Hold,
	device contracts.Device,
	input contracts.NativeInput,
) (bool, error) {
	if !sdkUnresolved(input) || input.HoldID != holder.HoldID || input.DeviceID != device.DeviceID ||
		input.SessionID != device.SessionID || input.Epoch != device.Epoch ||
		device.HoldID != holder.HoldID || holder.WorkspaceID != workspace ||
		holder.OwnerKind != "manual" || holder.PrincipalID == "" {
		return false, nil
	}
	command, originalHash, err := originalSDKCommand(input)
	if err != nil {
		return false, err
	}
	sessionID, _ := command.Payload["sessionId"].(string)
	if sessionID == "" {
		return false, errors.New("APP_SDK_RETIREMENT_SESSION_REQUIRED")
	}
	var session contracts.AppSDKSession
	if _, err := a.Store.GetInWorkspace(ctx, "app_sdk_session", sessionID, workspace, &session); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	state, _ := session.State.(string)
	if state != "closed" || session.HoldID != holder.HoldID || session.DeviceID != device.DeviceID ||
		session.NativeSessionID != input.SessionID || session.Epoch != input.Epoch ||
		session.SdkSessionID != command.Payload["sdkSessionId"] || session.App != command.App {
		return false, nil
	}
	closureID := sessionID + ":app_sdk_session"
	var closure contracts.ResourceClosure
	if _, err := a.Store.GetInWorkspace(ctx, "closure", closureID, workspace, &closure); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if closure.ResourceID != closureID || closure.Kind != "app_sdk_session" ||
		closure.OwnerScope != "manual" || closure.OwnerID != holder.HoldID ||
		closure.DeviceID != device.DeviceID || closure.Status != "closed" || closure.ProofRef == "" {
		return false, nil
	}
	record, err := sdkRetirementIdentity(input, sessionID, closure.ProofRef)
	if err != nil {
		return false, err
	}
	record.PrincipalID = holder.PrincipalID
	record.At = store.Now()
	var prior sdkRetirementRecord
	_, readErr := a.Store.GetInWorkspace(ctx, "app_sdk_retirement", input.InputID, workspace, &prior)
	switch {
	case readErr == nil:
		if prior.InputID != input.InputID || prior.OriginalHash != originalHash ||
			prior.SDKSessionID != sessionID || prior.SessionClosureRef != closure.ProofRef ||
			prior.PrincipalID != holder.PrincipalID || prior.Reason != record.Reason {
			return false, errors.New("APP_SDK_RETIREMENT_IDENTITY_MISMATCH")
		}
		return true, nil
	case !errors.Is(readErr, store.ErrNotFound):
		return false, readErr
	}
	if err := a.Store.Batch(ctx, []store.Doc{{
		Kind: "app_sdk_retirement", ID: input.InputID, Workspace: workspace, Value: record, CreateOnly: true,
	}}, "app_sdk.retired_effects_unknown", input.InputID, map[string]any{
		"decisionId": "sdk_retire_" + digest.Hash([]byte(originalHash+"\x00"+closure.ProofRef)),
		"effect":     "unknown",
		"reason":     record.Reason,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (a *Authority) sdkRetired(ctx context.Context, input contracts.NativeInput) bool {
	if !sdkUnresolved(input) {
		return false
	}
	var holder contracts.Hold
	if _, err := a.Store.Get(ctx, "hold", input.HoldID, &holder); err != nil {
		return false
	}
	var record sdkRetirementRecord
	if _, err := a.Store.GetInWorkspace(ctx, "app_sdk_retirement", input.InputID, holder.WorkspaceID, &record); err != nil {
		return false
	}
	expected, err := sdkRetirementIdentity(input, record.SDKSessionID, record.SessionClosureRef)
	return err == nil && record.InputID == input.InputID && record.OriginalHash == expected.OriginalHash &&
		record.PrincipalID != "" && record.At != "" && record.Reason == expected.Reason
}
