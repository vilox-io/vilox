package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

type nativeNetworkInterfaceProvider interface {
	NetworkInterfaces(context.Context, contracts.Device) ([]contracts.NativeNetworkInterface, error)
}

// Automatic iPhone opening first persists its real session owner. Its newly
// connected Runner hello supplies this session's original getifaddrs
// observation.
func (a *Authority) NetworkInterfaces(ctx context.Context, expected contracts.Device, workspace, session, principal string) (contracts.Device, []contracts.NativeNetworkInterface, error) {
	var planned contracts.NetworkSession
	if _, err := a.Store.GetInWorkspace(ctx, "network_session", session, workspace, &planned); err != nil {
		return expected, nil, err
	}
	if planned.State != "opening" || planned.DeviceID != expected.DeviceID || planned.Owner.Kind != "manual" || planned.Owner.PrincipalID != principal || planned.Address != "" || planned.SourceAddress != "" || expected.Platform != "ios" || expected.Kind != "physical" {
		return expected, nil, errors.New("NETWORK_ROUTE_OPENING_SESSION_REQUIRED")
	}
	provider, ok := a.providers[expected.Platform].(nativeNetworkInterfaceProvider)
	if !ok {
		return expected, nil, errors.New("PROVIDER_UNAVAILABLE")
	}
	interfaces, err := provider.NetworkInterfaces(ctx, expected)
	return expected, interfaces, err
}
