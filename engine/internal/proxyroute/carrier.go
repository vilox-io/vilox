package proxyroute

import "dev.vilox/engine/internal/devicehostroute"

// HostBinding projects this actual proxy route into the shared carrier port.
// It creates no service owner, session or proof of its own.
func HostBinding(route Route) devicehostroute.Binding {
	return devicehostroute.Binding{RouteID: route.RouteID, DeviceID: route.DeviceID, Platform: route.Platform,
		RuntimeKind: route.RuntimeKind, PlatformIdentityRef: route.PlatformIdentityRef, DebugTarget: route.DebugTarget,
		BootIdentity: route.BootIdentity, ConnectionGeneration: route.ConnectionGeneration, Kind: route.Kind,
		HostAddress: route.HostAddress, DeviceAddress: route.ProxyAddress, Metadata: route.Metadata}
}
