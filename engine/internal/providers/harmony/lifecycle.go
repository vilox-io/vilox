package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
)

func (p *Provider) ExecuteTool(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation == "install" || c.Operation == "reset" {
		return contracts.Receipt{}, errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
	}
	return contracts.Receipt{}, errors.New("HARMONY_NATIVE_OPERATION_REQUIRES_EXECUTION_SESSION")
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) (string, error) {
	return "", errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
}
