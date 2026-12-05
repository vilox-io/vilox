package android

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// Reattachment and preparation continuation resolve a current carrier for the
// same hardware. ADB handles and boot cycles are not execution ownership.
func (p *Provider) verifiedPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, r.BaseDevice)
}
