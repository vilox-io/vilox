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

// PrepareDeviceNetwork points the device's system proxy at devicePort and installs the CA.
// Platforms without system-proxy control (iOS, Harmony) return nil.
func (a *Authority) PrepareDeviceNetwork(ctx context.Context, d contracts.Device, devicePort int, caPEM []byte) error {
	provider, ok := a.providers[d.Platform].(deviceNetworkProvider)
	if !ok {
		return nil
	}
	if err := provider.InstallHostCA(ctx, d, caPEM); err != nil {
		return err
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
