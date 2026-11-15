//go:build darwin && !cgo

package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (p *Provider) discoverWirelessServices(context.Context) ([]contracts.WirelessCandidate, error) {
	return nil, errors.New("ANDROID_BONJOUR_REQUIRES_CGO")
}
