package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// NetworkInterfaces reads fresh facts from the exact prepared source. A stale
// hello, a new execution session, or a different binding cannot select a route.
func (a *Authority) NetworkInterfaces(ctx context.Context, expected contracts.Device) ([]contracts.NativeNetworkInterface, error) {
	source, ok := a.providers[expected.Platform].(interface {
		CurrentHello(context.Context, contracts.Device) (contracts.NativeHello, error)
	})
	if !ok || expected.PreparationID == "" || expected.SessionID == "" {
		return nil, errors.New("NETWORK_ROUTE_PREPARED_SOURCE_REQUIRED")
	}
	hello, err := source.CurrentHello(ctx, expected)
	if err != nil {
		return nil, err
	}
	current, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return nil, err
	}
	if current.Fenced || current.PlatformIdentityRef != expected.PlatformIdentityRef || current.BootIdentity != expected.BootIdentity || current.Epoch != expected.Epoch || current.ConnectionGeneration != expected.ConnectionGeneration || current.PreparationID != expected.PreparationID || current.SessionID != expected.SessionID {
		return nil, errors.New("NETWORK_ROUTE_DEVICE_CHANGED")
	}
	if hello.NetworkInterfaces.Status == "" {
		return nil, errors.New("NETWORK_ROUTE_INTERFACE_FACTS_UNAVAILABLE")
	}
	if hello.NetworkInterfaces.Status != "available" {
		return nil, errors.New("NATIVE_NETWORK_INTERFACES_UNAVAILABLE")
	}
	return hello.NetworkInterfaces.Interfaces, nil
}
