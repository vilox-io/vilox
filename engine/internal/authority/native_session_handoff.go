package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (a *Authority) requireNativeSessionHandoffRead(ctx context.Context, workspace, deviceID, attemptID, sessionID string) error {
	if attemptID == "" {
		return nil
	}
	intent, _, err := a.Store.NativeSessionHandoffIntent(ctx, workspace, deviceID, attemptID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if intent.NewSessionID != sessionID {
		return errors.New("NATIVE_SESSION_HANDOFF_READ_SESSION_CHANGED")
	}
	return nil
}

func (a *Authority) ConfirmPendingNativeSessionHandoff(ctx context.Context, workspace, deviceID, attemptID string) error {
	intent, _, err := a.Store.NativeSessionHandoffIntent(ctx, workspace, deviceID, attemptID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, release, err := a.ReadNative(ctx, workspace, intent.HoldID, attemptID, contracts.NativeReadRequest{Property: "keyboardVisible"})
	if release != nil {
		release()
	}
	return err
}

// confirmNativeSessionHandoffRead converts the pending successor created by a
// drained native read into a confirmed edge only after a later read succeeds
// on that exact replacement session.
func (a *Authority) confirmNativeSessionHandoffRead(ctx context.Context, workspace, deviceID, attemptID string) error {
	if attemptID == "" {
		return nil
	}
	lane := a.lane(deviceID)
	lane.Lock()
	defer lane.Unlock()

	intent, intentRevision, err := a.Store.NativeSessionHandoffIntent(ctx, workspace, deviceID, attemptID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	device, err := a.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	var attempt contracts.Attempt
	attemptRevision, err := a.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt)
	if err != nil {
		return err
	}
	var hold contracts.Hold
	holdRevision, err := a.Store.GetInWorkspace(ctx, "hold", intent.HoldID, workspace, &hold)
	if err != nil {
		return err
	}
	var closure contracts.ResourceClosure
	closureRevision, err := a.Store.GetInWorkspace(ctx, "closure", intent.OldClosureID, workspace, &closure)
	if err != nil {
		return err
	}
	if device.DeviceID != intent.DeviceID || device.SessionID != intent.NewSessionID ||
		device.PreparationID != intent.PreparationID || device.HoldID != intent.HoldID ||
		device.Epoch != intent.Epoch || device.Fenced {
		return errors.New("NATIVE_SESSION_HANDOFF_DEVICE_CHANGED")
	}
	if attempt.AttemptID != intent.AttemptID || attempt.RunID != intent.RunID ||
		attempt.DeviceID != intent.DeviceID || attempt.HoldID != intent.HoldID ||
		attempt.EpochAtStart != intent.Epoch || attempt.SessionIDAtStart == "" ||
		attempt.SealedAt != "" || attempt.Lifecycle != "running" {
		return errors.New("NATIVE_SESSION_HANDOFF_ATTEMPT_CHANGED")
	}
	if hold.HoldID != intent.HoldID || hold.WorkspaceID != workspace ||
		hold.DeviceID != intent.DeviceID || hold.OwnerKind != "run" ||
		hold.OwnerID != intent.RunID || hold.SessionID != intent.NewSessionID ||
		hold.Epoch != intent.Epoch || hold.State != "active" {
		return errors.New("NATIVE_SESSION_HANDOFF_HOLD_CHANGED")
	}
	if closure.ResourceID != intent.OldClosureID || closure.Kind != "native_session" ||
		closure.DeviceID != intent.DeviceID || closure.OwnerScope != "run" ||
		closure.OwnerID != intent.RunID || closure.Status != "closed" ||
		closure.ProofRef != intent.OldClosureProof {
		return errors.New("NATIVE_SESSION_HANDOFF_CLOSURE_CHANGED")
	}

	headID := store.NativeSessionSuccessorHeadID(intent.DeviceID, intent.AttemptID)
	var head store.NativeSessionSuccessorHead
	headRevision, headErr := a.Store.GetInWorkspace(ctx, "native_session_successor", headID, workspace, &head)
	createHead := errors.Is(headErr, store.ErrNotFound)
	if headErr != nil && !createHead {
		return headErr
	}
	if createHead {
		if attempt.SessionIDAtStart != intent.OldSessionID {
			return errors.New("NATIVE_SESSION_HANDOFF_START_CHANGED")
		}
		head = store.NativeSessionSuccessorHead{
			Contract: store.NativeSessionSuccessorContract, WorkspaceID: workspace,
			DeviceID: intent.DeviceID, RunID: intent.RunID, AttemptID: intent.AttemptID,
			HoldID: intent.HoldID, PreparationID: intent.PreparationID, Epoch: intent.Epoch,
			FromSessionID: intent.OldSessionID, HandoffIDs: []string{},
		}
	} else if head.CurrentSessionID != intent.OldSessionID || head.RunID != intent.RunID ||
		head.HoldID != intent.HoldID || head.PreparationID != intent.PreparationID ||
		head.Epoch != intent.Epoch || head.FromSessionID != attempt.SessionIDAtStart {
		return errors.New("NATIVE_SESSION_HANDOFF_CHAIN_CHANGED")
	}

	edge := intent
	edge.ReadConfirmedAt = store.Now()
	head.CurrentSessionID = edge.NewSessionID
	head.HandoffIDs = append(append([]string{}, head.HandoffIDs...),
		store.NativeSessionHandoffID(edge.DeviceID, edge.OldSessionID, edge.NewSessionID))
	head.UpdatedAt = edge.ReadConfirmedAt
	docs := []store.Doc{
		{Kind: "native_session_handoff", ID: store.NativeSessionHandoffID(edge.DeviceID, edge.OldSessionID, edge.NewSessionID), Workspace: workspace, Value: edge, CreateOnly: true},
		{Kind: "native_session_handoff_intent", ID: store.NativeSessionHandoffIntentID(edge.DeviceID, edge.AttemptID), Workspace: workspace, Expected: &intentRevision, Delete: true},
		store.DeviceBindingGuard(device),
		{Kind: "attempt", ID: edge.AttemptID, Workspace: workspace, ReadOnly: true, Expected: &attemptRevision},
		{Kind: "hold", ID: edge.HoldID, Workspace: workspace, ReadOnly: true, Expected: &holdRevision},
		{Kind: "closure", ID: edge.OldClosureID, Workspace: workspace, ReadOnly: true, Expected: &closureRevision},
	}
	if createHead {
		docs = append(docs, store.Doc{Kind: "native_session_successor", ID: headID, Workspace: workspace, Value: head, CreateOnly: true})
	} else {
		docs = append(docs, store.Doc{Kind: "native_session_successor", ID: headID, Workspace: workspace, Value: head, Expected: &headRevision})
	}
	return a.Store.BatchEvents(ctx, docs, "device.session_handoff_read_confirmed", edge.DeviceID, map[string]any{
		"attemptId": edge.AttemptID, "holdId": edge.HoldID,
		"oldSessionId": edge.OldSessionID, "newSessionId": edge.NewSessionID,
	}, []string{workspace})
}

// RecoverAppSDKSessionSuccessor closes the gap where an attempt-level native
// read was drained into a fresh transport before the App SDK consumer saw the
// pending handoff. It creates the same durable intent from the exact old
// session closure, performs one fresh native read, and returns only after the
// complete successor chain is confirmed. The failed read and every earlier
// App SDK input remain unchanged.
func (a *Authority) RecoverAppSDKSessionSuccessor(ctx context.Context, workspace, deviceID, attemptID, oldSessionID string) (string, error) {
	if workspace == "" || deviceID == "" || attemptID == "" || oldSessionID == "" {
		return "", errors.New("NATIVE_SESSION_HANDOFF_SCOPE_REQUIRED")
	}
	var attempt contracts.Attempt
	attemptRevision, err := a.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt)
	if err != nil {
		return "", err
	}
	if attempt.AttemptID != attemptID || attempt.DeviceID != deviceID || attempt.RunID == "" ||
		attempt.HoldID == "" || attempt.EpochAtStart == "" || attempt.SessionIDAtStart != oldSessionID ||
		attempt.SealedAt != "" || attempt.Lifecycle != "running" {
		return "", errors.New("NATIVE_SESSION_HANDOFF_ATTEMPT_CHANGED")
	}
	current, err := a.Device(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if current.DeviceID != deviceID || current.PreparationID == "" || current.HoldID != attempt.HoldID ||
		current.Epoch != attempt.EpochAtStart || current.SessionID == "" || current.SessionID == oldSessionID || current.Fenced {
		return "", errors.New("NATIVE_SESSION_HANDOFF_DEVICE_CHANGED")
	}
	var hold contracts.Hold
	holdRevision, err := a.Store.GetInWorkspace(ctx, "hold", attempt.HoldID, workspace, &hold)
	if err != nil {
		return "", err
	}
	if hold.HoldID != attempt.HoldID || hold.WorkspaceID != workspace || hold.DeviceID != deviceID ||
		hold.OwnerKind != "run" || hold.OwnerID != attempt.RunID || hold.State != "active" ||
		hold.SessionID != current.SessionID || hold.Epoch != current.Epoch {
		return "", errors.New("NATIVE_SESSION_HANDOFF_HOLD_CHANGED")
	}
	var closure contracts.ResourceClosure
	closureID := sessionResourceID(deviceID, oldSessionID)
	closureRevision, err := a.Store.GetInWorkspace(ctx, "closure", closureID, workspace, &closure)
	if err != nil {
		return "", err
	}
	if !nativeSessionClosed(closure, deviceID, oldSessionID) || closure.OwnerScope != "run" || closure.OwnerID != attempt.RunID {
		return "", errors.New("NATIVE_SESSION_HANDOFF_CLOSURE_CHANGED")
	}
	inputs, err := a.Store.SessionInputs(ctx, workspace, deviceID, oldSessionID)
	if err != nil {
		return "", err
	}
	for _, raw := range inputs {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return "", err
		}
		if pending(input) || input.CertaintyMode == "app_sdk" && sdkUnresolved(input) {
			return "", errors.New("APP_SDK_UNCONFIRMED")
		}
	}
	intentID := store.NativeSessionHandoffIntentID(deviceID, attemptID)
	var existing store.NativeSessionHandoff
	_, intentErr := a.Store.GetInWorkspace(ctx, "native_session_handoff_intent", intentID, workspace, &existing)
	if errors.Is(intentErr, store.ErrNotFound) {
		intent := store.NativeSessionHandoff{
			Contract: store.NativeSessionHandoffContract, WorkspaceID: workspace,
			DeviceID: deviceID, RunID: attempt.RunID, AttemptID: attemptID,
			HoldID: attempt.HoldID, PreparationID: current.PreparationID, Epoch: current.Epoch,
			OldSessionID: oldSessionID, NewSessionID: current.SessionID,
			OldClosureID: closureID, OldClosureProof: closure.ProofRef,
			OldClosureOwner: closure.OwnerScope, OldClosureOwnerID: closure.OwnerID, CreatedAt: store.Now(),
		}
		err = a.Store.BatchEvents(ctx, []store.Doc{
			{Kind: "attempt", ID: attemptID, Workspace: workspace, ReadOnly: true, Expected: &attemptRevision},
			{Kind: "hold", ID: hold.HoldID, Workspace: workspace, ReadOnly: true, Expected: &holdRevision},
			{Kind: "closure", ID: closureID, Workspace: workspace, ReadOnly: true, Expected: &closureRevision},
			store.DeviceBindingGuard(current),
			{Kind: "native_session_handoff_intent", ID: intentID, Workspace: workspace, Value: intent, CreateOnly: true},
		}, "device.session_handoff_adopted", deviceID, map[string]any{
			"attemptId": attemptID, "holdId": attempt.HoldID,
			"oldSessionId": oldSessionID, "newSessionId": current.SessionID,
		}, []string{workspace})
		if err != nil {
			return "", err
		}
	} else if intentErr != nil {
		return "", intentErr
	} else if existing.DeviceID != deviceID || existing.AttemptID != attemptID ||
		existing.HoldID != attempt.HoldID || existing.OldSessionID != oldSessionID ||
		existing.NewSessionID != current.SessionID || existing.OldClosureID != closureID ||
		existing.OldClosureProof != closure.ProofRef {
		return "", errors.New("NATIVE_SESSION_HANDOFF_INTENT_CHANGED")
	}
	_, release, err := a.ReadNative(ctx, workspace, attempt.HoldID, attemptID, contracts.NativeReadRequest{Property: "keyboardVisible"})
	if release != nil {
		release()
	}
	if err != nil {
		return "", err
	}
	if _, err = a.Store.NativeSessionSuccessor(ctx, workspace, deviceID, attemptID, oldSessionID, current.SessionID); err != nil {
		return "", err
	}
	return current.SessionID, nil
}
