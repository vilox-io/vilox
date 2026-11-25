package api

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

type networkAddressPair struct{ host, device netip.Addr }

// iosPacketListenPair is the one rule shared by open and rebind: the
// Session listener binds the selected host address on a system port and
// admits only the selected device address as its source.
func iosPacketListenPair(ctx context.Context, facts []contracts.NativeNetworkInterface) (listen, source string, err error) {
	pair, err := iosPacketNetworkAddress(ctx, facts)
	if err != nil {
		return "", "", err
	}
	return net.JoinHostPort(pair.host.String(), "0"), pair.device.String(), nil
}

// PacketTunnel needs an ordinary data path to the Mac. A CoreDevice
// point-to-point address can carry Apple debugging without accepting the
// extension's TCP connection.
func iosPacketNetworkAddress(ctx context.Context, facts []contracts.NativeNetworkInterface) (networkAddressPair, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return networkAddressPair{}, err
	}
	type hostInterface struct {
		prefix netip.Prefix
		index  int
	}
	hosts := map[netip.Addr]hostInterface{}
	scopes := map[int]bool{}
	for _, network := range interfaces {
		if network.Flags&net.FlagUp == 0 || network.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addresses, err := network.Addrs()
		if err != nil {
			return networkAddressPair{}, err
		}
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && prefix.Addr().IsGlobalUnicast() {
				hosts[prefix.Addr()] = hostInterface{prefix, network.Index}
				scopes[network.Index] = true
			}
		}
	}
	onLink := map[networkAddressPair]bool{}
	routed := map[networkAddressPair]bool{}
	for _, fact := range facts {
		address, err := netip.ParseAddr(fact.Address)
		if err != nil || !address.IsGlobalUnicast() || fact.PrefixLength < 0 || fact.PrefixLength > int64(address.BitLen()) {
			return networkAddressPair{}, errors.New("NETWORK_ROUTE_INTERFACE_FACTS_INVALID")
		}
		if _, local := hosts[address]; local {
			continue
		}
		device := netip.PrefixFrom(address, int(fact.PrefixLength))
		probe := func(index int) bool {
			hostAddress, err := netplane.ProbeHostRouteSource(ctx, address, index)
			host, found := hosts[hostAddress]
			if err != nil || !found || index != 0 && host.index != index {
				return false
			}
			pair := networkAddressPair{hostAddress, address}
			if host.prefix.Contains(address) && device.Contains(hostAddress) {
				onLink[pair] = true
				return true
			}
			if hostAddress.IsPrivate() && address.IsPrivate() {
				routed[pair] = true
				return true
			}
			return false
		}
		if !probe(0) {
			// A VPN can own the default route to this peer even when the
			// session's listener can reach it on an ordinary interface.
			for index := range scopes {
				probe(index)
			}
		}
		if err := ctx.Err(); err != nil {
			return networkAddressPair{}, err
		}
	}
	for _, candidates := range []map[networkAddressPair]bool{onLink, routed} {
		for _, ipv4 := range []bool{true, false} {
			var match networkAddressPair
			for pair := range candidates {
				if pair.host.Is4() == ipv4 {
					if match.host.IsValid() {
						return networkAddressPair{}, errors.New("NETWORK_ROUTE_MULTIPLE_LOCAL_NETWORKS")
					}
					match = pair
				}
			}
			if match.host.IsValid() {
				return match, nil
			}
		}
	}
	return networkAddressPair{}, errors.New("NETWORK_ROUTE_NO_SHARED_NETWORK")
}

func (s *Server) openAutomaticNetwork(ctx context.Context, principal authz.Principal, workspace string, device contracts.Device, rules []netplane.Rule) (any, error) {
	if s.Net.Routes == nil {
		return nil, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	route, err := resolveNetworkTestRoute(device)
	if err != nil {
		return nil, err
	}
	var intent netplane.Session
	var facts []contracts.NativeNetworkInterface
	if route.AddressPair {
		// The address pair comes from this Session's own Agent hello, so the
		// owner is persisted before any device effect.
		if err = principal.Require("control.manual", workspace, true); err != nil {
			return nil, err
		}
		intent, err = s.Net.BeginAutomaticOpen(ctx, netplane.Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: principal.ID}, DeviceID: device.DeviceID, Rules: rules})
		if err != nil {
			return nil, err
		}
		device, facts, err = s.Authority.NetworkInterfaces(ctx, device, workspace, intent.SessionID, principal.ID)
		if err != nil {
			return nil, &routePreparationError{sessionID: intent.SessionID, cause: err}
		}
	}
	listen, source, err := route.listenPair(ctx, facts)
	if err != nil {
		if intent.SessionID != "" {
			return nil, &routePreparationError{sessionID: intent.SessionID, cause: err}
		}
		return nil, err
	}
	var session netplane.Session
	if intent.SessionID != "" {
		session, err = s.Net.CompleteAutomaticOpen(ctx, intent, listen, source)
		if err != nil {
			return nil, &routePreparationError{sessionID: intent.SessionID, cause: err}
		}
	} else {
		session, err = s.Net.Open(ctx, netplane.Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: principal.ID}, DeviceID: device.DeviceID, Address: listen, SourceAddress: source, Rules: rules})
		if err != nil {
			return nil, err
		}
	}
	// Use this listener's system-assigned port as the device port. The
	// existing route owner must prove it is free; never rebind another owner.
	request, err := route.request(session.Address)
	if err != nil {
		return nil, &routePreparationError{sessionID: session.SessionID, cause: err}
	}
	prepared, err := s.Net.PrepareProxyRoute(ctx, workspace, session.SessionID, device, request)
	if err != nil {
		return nil, &routePreparationError{sessionID: session.SessionID, route: prepared, cause: err}
	}
	_, err = s.Store.GetInWorkspace(ctx, "network_session", session.SessionID, workspace, &session)
	return session, err
}
