package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"maps"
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
	// The carrier changes; the executor's frozen App scope and configuration do not.
	parameters := maps.Clone(source.Parameters)
	parameters["address"] = request.Address
	parameters["binding"] = maps.Clone(source.BindingProof)
	record, err := a.runPreparation(ctx, device, providers.Preparation{WorkspaceID: workspace}, "wireless", parameters, false, &d)
	return record.CandidateDevice, err
}
