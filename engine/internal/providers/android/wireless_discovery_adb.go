//go:build !darwin

package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"time"
)

func (p *Provider) discoverWirelessServices(ctx context.Context) ([]contracts.WirelessCandidate, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"mdns", "services"}, Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	return parseWirelessServices(raw)
}
