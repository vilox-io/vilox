package netplane

import (
	"context"
	"net"
	"net/netip"
	"slices"

	"dev.vilox/engine/internal/contracts"
)

func captureHostAddressesField(values []string) *[]string {
	field := slices.Clone(values)
	return &field
}

// captureHostAddresses derives only the exact on-link services this device is
// already authorized to reach through a current direct device-to-host route.
// A connected LAN route otherwise wins over an App VPN's default route.
func (n *Netplane) captureHostAddresses(ctx context.Context, workspace string, device contracts.Device) ([]string, error) {
	if n.HostRoutes == nil {
		return []string{}, nil
	}
	routes, err := n.HostRoutes.List(ctx, workspace)
	if err != nil {
		return nil, err
	}
	local, err := captureLocalInterfaceAddresses()
	if err != nil {
		return nil, err
	}
	addresses := []string{}
	for _, route := range routes {
		if route.State != "ready" || route.DeviceID != device.DeviceID || route.PlatformIdentityRef != device.PlatformIdentityRef ||
			route.DebugTarget != device.DebugTarget ||
			route.Kind != "direct" || route.BootIdentity != "" && route.BootIdentity != device.BootIdentity ||
			route.ConnectionGeneration != "" && route.ConnectionGeneration != device.ConnectionGeneration {
			continue
		}
		endpoint, err := netip.ParseAddrPort(route.DeviceAddress)
		if err != nil {
			continue
		}
		address := endpoint.Addr().Unmap()
		if endpoint.Port() == 0 || address.Zone() != "" || address.IsLoopback() || address.IsUnspecified() ||
			address.IsMulticast() || !local[address] {
			continue
		}
		value := address.String()
		if !slices.Contains(addresses, value) {
			addresses = append(addresses, value)
		}
	}
	slices.Sort(addresses)
	return addresses, nil
}

func captureLocalInterfaceAddresses() (map[netip.Addr]bool, error) {
	raw, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	addresses := map[netip.Addr]bool{}
	for _, value := range raw {
		prefix, err := netip.ParsePrefix(value.String())
		if err != nil {
			continue
		}
		address := prefix.Addr().Unmap()
		if address.IsLoopback() || address.IsUnspecified() || address.IsMulticast() {
			continue
		}
		addresses[address] = true
	}
	return addresses, nil
}
