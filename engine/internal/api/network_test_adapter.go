package api

import (
	"context"
	"errors"
	"net"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

const (
	codeNetworkRoutePlatformUnsupported = "NETWORK_ROUTE_PLATFORM_UNSUPPORTED"
	codeNetworkRouteRuntimeRequired     = "NETWORK_ROUTE_RUNTIME_REQUIRED"
	codeNetworkRouteListenerInvalid     = "NETWORK_ROUTE_LISTENER_ADDRESS_INVALID"

	networkTestLoopbackListen = "127.0.0.1:0"
	networkTestLoopbackSource = "127.0.0.1"
)

// networkTestRoute is the one platform dispatch of a NetworkTestSession,
// shared by automatic open, rebind, verification and cut. No caller supplies
// an IP or port: a reverse route uses the Session listener's own system port,
// a loopback direct route uses the Mac loopback, and an address-pair route
// uses the pair selected from the device's own Agent interface facts.
//
//	android physical|simulator  reverse  adb-reverse        android-vpn-apps
//	harmony physical|simulator  reverse  hdc-rport-reverse  harmony-agent-vpn-apps
//	ios physical                direct   address-pair       ios-packet-tunnel
//	ios simulator               direct   mac-loopback       ios-host-capture-apps
type networkTestRoute struct {
	Platform string
	Runtime  string
	// Route is the proxy route kind; RouteEndpoint names its carrier.
	Route         string
	RouteEndpoint string
	// Capability is the capture source this route serves.
	Capability string
	// AddressPair: the listener address pair comes from Agent interfaces and
	// moves on a rebind together with the packet carrier.
	AddressPair bool
	// Cut lists, in closure order, the owners of effects this route can leave
	// on the device or host. The Session closure runs every one of them and
	// writes one ClosureOutcome.
	Cut []string
}

func resolveNetworkTestRoute(d contracts.Device) (networkTestRoute, error) {
	r := networkTestRoute{Platform: d.Platform, Runtime: d.Kind}
	switch d.Platform {
	case "android":
		r.Route, r.RouteEndpoint, r.Capability = "reverse", "adb-reverse", "android-vpn-apps"
		r.Cut = []string{"android-capture", "attempt-captures", "proxy-route", "listener"}
	case "harmony":
		// Physical and simulator both reach the Session listener through an
		// HDC rport reverse mapping; no LAN, host loopback or VM-process
		// direct path is used.
		r.Route, r.RouteEndpoint, r.Capability = "reverse", "hdc-rport-reverse", "harmony-agent-vpn-apps"
		r.Cut = []string{"harmony-capture", "packet-carrier", "attempt-captures", "proxy-route", "listener"}
	case "ios":
		r.Route = "direct"
		if d.Kind == "physical" {
			r.RouteEndpoint, r.Capability, r.AddressPair = "address-pair", "ios-packet-tunnel", true
			r.Cut = []string{"ios-packet-capture", "packet-carrier", "attempt-captures", "proxy-route", "listener"}
		} else {
			r.RouteEndpoint, r.Capability = "mac-loopback", "ios-host-capture-apps"
			r.Cut = []string{"host-capture", "host-route-capture", "attempt-captures", "proxy-route", "listener"}
		}
	default:
		return r, errors.New(codeNetworkRoutePlatformUnsupported)
	}
	if d.Kind != "physical" && d.Kind != "simulator" {
		return r, errors.New(codeNetworkRouteRuntimeRequired)
	}
	return r, nil
}

// listenPair is the listener address and admitted source of this route.
func (r networkTestRoute) listenPair(ctx context.Context, facts []contracts.NativeNetworkInterface) (string, string, error) {
	if !r.AddressPair {
		return networkTestLoopbackListen, networkTestLoopbackSource, nil
	}
	return iosPacketListenPair(ctx, facts)
}

// request is the proxy route request for the bound Session listener.
func (r networkTestRoute) request(listenAddress string) (contracts.ProxyRouteRequest, error) {
	request := contracts.ProxyRouteRequest{Kind: r.Route}
	if r.Route != "reverse" {
		return request, nil
	}
	_, port, err := net.SplitHostPort(listenAddress)
	if err == nil {
		request.DevicePort, err = strconv.ParseInt(port, 10, 64)
	}
	if err != nil || request.DevicePort < 1 {
		return request, errors.New(codeNetworkRouteListenerInvalid)
	}
	return request, nil
}

// verifyNetworkTestRoute is the one verification after a route moved. A
// borrowed Session keeps its Run owner and is verified by the Run admission
// the next attempt consumes; an address-pair route rebuilds its packet plan
// and carrier first; every other route uses the original capture verify.
func (s *Server) verifyNetworkTestRoute(ctx context.Context, p authz.Principal, workspace string, session netplane.Session, route networkTestRoute, requireActive bool) error {
	switch {
	case netplane.RunRebindOwner(session):
		return s.Net.VerifyRunRebind(ctx, workspace, session.SessionID)
	case route.AddressPair:
		_, err := s.Net.VerifyRebindIOSPacketCapture(ctx, p, workspace, session.SessionID, requireActive)
		return err
	default:
		_, err := s.Net.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: session.SessionID})
		return err
	}
}
