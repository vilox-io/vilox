package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (a *Authority) ConnectWireless(ctx context.Context, workspace, device string, request providers.WirelessRequest) (contracts.Device, error) {
	lock := a.lane(device)
	lock.Lock()
	d, err := a.Device(ctx, device)
	if err != nil {
		lock.Unlock()
		return contracts.Device{}, err
	}
	source, err := a.completedPreparationBinding(ctx, d)
	lock.Unlock()
	if err != nil {
		return d, err
	}
	// The existing binding is a prerequisite; a switch records its own independent resource owner.
	// It does not install or rotate native credentials.
	record, err := a.runPreparation(providers.WithPairCode(ctx, request.PairCode), device, providers.Preparation{WorkspaceID: workspace}, "wireless", map[string]any{"address": request.Address, "pairAddress": request.PairAddress, "binding": source.BindingProof}, false, &d)
	return record.CandidateDevice, err
}
