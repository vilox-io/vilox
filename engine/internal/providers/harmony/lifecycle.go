package harmony

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"errors"
)

func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) error {
	return errors.New("HARMONY_RESET_UNSUPPORTED")
}
