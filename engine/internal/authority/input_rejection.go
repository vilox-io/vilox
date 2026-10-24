package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Called under the input lane, after the transport matched a synchronous
// pre-admission refusal to the exact command. Keep it separate from journal
// settlement: the native executor never admitted this input or made a receipt.
func (a *Authority) settleRequestRejectionLocked(workspace string, input contracts.NativeInput, sent contracts.Device, rejection contracts.NativeInputRejection) (contracts.NativeInput, error) {
	current, err := a.Device(context.Background(), input.DeviceID)
	if err != nil || !pending(input) || current.ActiveInputID != input.InputID ||
		current.ControllerBinding != sent.ControllerBinding || current.ProviderInstance != sent.ProviderInstance ||
		current.JournalInstanceID != sent.JournalInstanceID {
		return a.uncertainLocked(workspace, input)
	}
	rejected := input
	rejected.Settlement = "rejected_before_effect"
	rejected.RequestRejection = rejection
	current.ActiveInputID = ""
	if err := a.Store.Batch(context.Background(), []store.Doc{
		{Kind: "input", ID: input.InputID, Workspace: workspace, Value: rejected},
		{Kind: "device", ID: current.DeviceID, Value: current},
	}, "input.rejected", input.InputID, nil); err != nil {
		return a.uncertainLocked(workspace, input)
	}
	return rejected, nil
}
