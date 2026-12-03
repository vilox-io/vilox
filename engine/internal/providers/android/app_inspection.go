package android

import (
	"context"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) InspectApp(ctx context.Context, d contracts.Device, appID string) (providers.AppInspection, error) {
	inventory, err := p.Apps(ctx, d)
	if err != nil {
		return providers.AppInspection{}, err
	}
	return providers.InspectionFromInventory(d, appID, inventory)
}
