package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// An interrupted terminate dispatched to an executor that then died cannot be
// settled by that executor. The termination end state — the target App not
// running — is independently provable when three facts align:
//
//  1. The original input is the run's final admitted operation on that device:
//     nothing after it could have restarted the App.
//  2. The executor session that owned the input is fully closed, so no
//     in-flight SDK effect can still be applying.
//  3. The platform's own process inventory, read on the pinned hardware
//     carrier, shows the App absent. This is a fresh observation, not a replay.
//
// Terminate is idempotent: its business effect is the end state, not the SDK
// call. Unlike act inputs, there is no intermediate partial effect to lose.
// The reconciliation records the proof chain and settles the original input as
// verified_tool_receipt; it never dispatches another terminate.
type terminateReconciliation struct {
	InputID   string `json:"inputId"`
	AppID     string `json:"appId"`
	Proof     string `json:"proof"`
	At        string `json:"at"`
	SessionID string `json:"sessionId"`
}

func terminateReconciliationID(input contracts.NativeInput) string {
	return "terminate-reconciliation:" + input.InputID
}

func (a *Authority) terminateReleaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	if input.Operation != "terminate" || input.CertaintyMode != "native_rpc" {
		return false
	}
	var record terminateReconciliation
	var holder contracts.Hold
	if _, err := a.Store.Get(ctx, "hold", input.HoldID, &holder); err != nil {
		return false
	}
	_, err := a.Store.GetInWorkspace(ctx, "terminate_reconciliation", input.InputID, holder.WorkspaceID, &record)
	if err != nil {
		return false
	}
	payload, _ := input.Payload.(map[string]any)
	app, _ := payload["app"].(string)
	return record.InputID == input.InputID && record.AppID == app && record.Proof != "" && record.At != "" && record.SessionID == input.SessionID
}

// reconcileTerminatedApp proves the end state of one interrupted terminate.
// The caller must hold the device lane. It returns the original input settled
// through independent evidence, or the untouched input with the proof error.
func (a *Authority) reconcileTerminatedApp(ctx context.Context, workspace string, input contracts.NativeInput, device contracts.Device, hold contracts.Hold) (contracts.NativeInput, error) {
	payload, _ := input.Payload.(map[string]any)
	app, _ := payload["app"].(string)
	if app == "" || input.Operation != "terminate" || input.Settlement != "interrupted" || input.CertaintyMode != "native_rpc" {
		return input, errors.New("TERMINATE_RECONCILIATION_SCOPE_INVALID")
	}
	// Only the run's final admitted operation can be reconciled this way:
	// any later input could have restarted the App. InputState pins the exact
	// ledger position; the original record remains authoritative.
	state, err := a.Store.InputState(ctx, input.OwnerID, input.DeviceID)
	if err != nil {
		return input, err
	}
	if state.AfterInput != input.InputID {
		// Another terminate for the same App cannot restart it either; only a
		// non-terminate input after this one invalidates the end-state proof.
		var after contracts.NativeInput
		if _, afterErr := a.Store.GetInWorkspace(ctx, "input", state.AfterInput, workspace, &after); afterErr != nil {
			return input, errors.Join(errors.New("TERMINATE_RECONCILIATION_NOT_FINAL_INPUT"), afterErr)
		}
		afterPayload, _ := after.Payload.(map[string]any)
		if after.Operation != "terminate" || afterPayload["app"] != app {
			return input, errors.New("TERMINATE_RECONCILIATION_NOT_FINAL_INPUT")
		}
	}
	// The executor session must be fully closed. An in-flight SDK effect on a
	// live session could still be applying; only its closed producer chain
	// proves nothing further will execute.
	var closure contracts.ResourceClosure
	if _, err := a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), workspace, &closure); err != nil {
		return input, err
	}
	if !nativeSessionClosed(closure, input.DeviceID, input.SessionID) {
		return input, errors.New("TERMINATE_RECONCILIATION_SESSION_NOT_CLOSED")
	}
	// Read the platform's process inventory on the pinned hardware carrier.
	// This observation is new evidence, never a replayed termination.
	manager, ok := a.providers[device.Platform].(interface {
		ConfirmAppAbsent(context.Context, contracts.Device, string) (string, error)
	})
	if !ok {
		return input, errors.New("TERMINATE_RECONCILIATION_PLATFORM_UNSUPPORTED")
	}
	carrier := device
	carrier.HoldID = ""
	carrier.ActiveInputID = ""
	proof, err := manager.ConfirmAppAbsent(ctx, carrier, app)
	if err != nil {
		return input, err
	}
	record := terminateReconciliation{InputID: input.InputID, AppID: app, Proof: proof, At: store.Now(), SessionID: input.SessionID}
	// Settle the original input with verified evidence. The proof record and
	// the input update share one atomic commit; a crash before it leaves the
	// input interrupted and this reconciliation repeatable.
	inputRevision, err := a.Store.GetInWorkspace(ctx, "input", input.InputID, workspace, &input)
	if err != nil {
		return input, err
	}
	if input.Settlement != "interrupted" {
		return input, errors.New("TERMINATE_RECONCILIATION_INPUT_CHANGED")
	}
	settled := input
	settled.Settlement = "settled_ok"
	settled.StudioState = "completed"
	settled.Execution.Status = "completed"
	settled.Execution.Code = ""
	settled.Execution.Partial = false
	docs := []store.Doc{
		{Kind: "terminate_reconciliation", ID: input.InputID, Workspace: workspace, Value: record, CreateOnly: true},
		{Kind: "input", ID: input.InputID, Workspace: workspace, Value: settled, Expected: &inputRevision},
	}
	if err := a.Store.Batch(ctx, docs, "device.terminate_reconciled", input.DeviceID, map[string]any{"proof": proof, "app": app}); err != nil {
		return input, err
	}
	return settled, nil
}

// RetireRunAppReconciled is the finalizer's reconciliation entry point. It
// runs before the platform-manager fallback: when the interrupted terminate
// can be proven complete through independent evidence, no new dispatch is
// needed at all.
func (a *Authority) retireRunAppReconciled(ctx context.Context, workspace, holdID, inputID, app string) (contracts.NativeInput, bool, error) {
	var input contracts.NativeInput
	if _, err := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &input); err != nil {
		return input, false, err
	}
	if input.Settlement != "interrupted" || input.Operation != "terminate" {
		return input, false, nil
	}
	payload, _ := input.Payload.(map[string]any)
	if payload["app"] != app {
		return input, false, nil
	}
	var hold contracts.Hold
	if _, err := a.Store.GetInWorkspace(ctx, "hold", holdID, workspace, &hold); err != nil {
		return input, false, err
	}
	lock := a.lane(input.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return input, false, err
	}
	defer lock.Unlock()
	device, err := a.Device(ctx, input.DeviceID)
	if err != nil {
		return input, false, err
	}
	if device.SessionID != input.SessionID || device.HoldID != holdID {
		return input, false, errors.New("TERMINATE_RECONCILIATION_DEVICE_CHANGED")
	}
	settled, err := a.reconcileTerminatedApp(ctx, workspace, input, device, hold)
	if err != nil {
		return input, false, err
	}
	return settled, settled.Settlement == "settled_ok", nil
}

