package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
)

func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) error {
	return errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
}
