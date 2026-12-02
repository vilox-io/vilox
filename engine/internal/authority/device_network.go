package authority

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

type deviceNetworkProvider interface {
	SetDeviceProxy(context.Context, contracts.Device, int) error
	ClearDeviceProxy(context.Context, contracts.Device) error
	InstallHostCA(context.Context, contracts.Device, []byte) error
}

// InstallDeviceCA installs the Vilox CA before a capture session verifies
// device trust. Platforms that install it through the session (Harmony) return nil.
func (a *Authority) InstallDeviceCA(ctx context.Context, d contracts.Device, caPEM []byte) error {
	provider, ok := a.providers[d.Platform].(deviceNetworkProvider)
	if !ok {
		return nil
	}
	return provider.InstallHostCA(ctx, d, caPEM)
}

// SetDeviceProxy points the device's system proxy at the session port.
func (a *Authority) SetDeviceProxy(ctx context.Context, d contracts.Device, devicePort int) error {
	provider, ok := a.providers[d.Platform].(deviceNetworkProvider)
	if !ok {
		return nil
	}
	return provider.SetDeviceProxy(ctx, d, devicePort)
}

func (a *Authority) ClearDeviceNetwork(ctx context.Context, d contracts.Device) error {
	provider, ok := a.providers[d.Platform].(deviceNetworkProvider)
	if !ok {
		return nil
	}
	return provider.ClearDeviceProxy(ctx, d)
}
