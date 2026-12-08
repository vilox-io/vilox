//go:build darwin && !cgo

package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"errors"
)

func (p *Provider) discoverWirelessServices(context.Context) ([]contracts.WirelessCandidate, error) {
	return nil, errors.New("ANDROID_BONJOUR_REQUIRES_CGO")
}
