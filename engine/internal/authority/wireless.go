package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (a *Authority) ConnectWireless(ctx context.Context, workspace, device string, request providers.WirelessRequest) (contracts.Device, error) {
	var binding map[string]any
	if _, err := a.Store.Get(ctx, "native_binding", device, &binding); err != nil {
		return contracts.Device{}, err
	}
	// The existing binding is a prerequisite; a switch records its own independent resource owner.
	// It does not install or rotate native credentials.
	record, err := a.runPreparation(providers.WithPairCode(ctx, request.PairCode), device, providers.Preparation{WorkspaceID: workspace}, "wireless", map[string]any{"address": request.Address, "pairAddress": request.PairAddress, "binding": binding}, false)
	return record.CandidateDevice, err
}
