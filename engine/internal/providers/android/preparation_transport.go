package android

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Reattachment and preparation continuation resolve a current carrier for the
// same hardware. ADB handles and boot cycles are not execution ownership.
func (p *Provider) verifiedPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, r.BaseDevice)
}
