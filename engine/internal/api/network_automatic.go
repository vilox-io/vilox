package api

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

type networkAddressPair struct{ host, device netip.Addr }

// PacketTunnel needs an ordinary data path to the Mac. A CoreDevice
// point-to-point address can carry Apple debugging without accepting the
// extension's TCP connection.
func iosPacketNetworkAddress(ctx context.Context, facts []contracts.NativeNetworkInterface) (networkAddressPair, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return networkAddressPair{}, err
	}
	hosts := map[netip.Addr]netip.Prefix{}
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
				hosts[prefix.Addr()] = prefix
			}
		}
	}
	onLink := map[networkAddressPair]bool{}
	routed := map[networkAddressPair]bool{}
	var dialer net.Dialer
	for _, fact := range facts {
		address, err := netip.ParseAddr(fact.Address)
		if err != nil || !address.IsGlobalUnicast() || fact.PrefixLength < 0 || fact.PrefixLength > int64(address.BitLen()) {
			return networkAddressPair{}, errors.New("NETWORK_ROUTE_INTERFACE_FACTS_INVALID")
		}
		if _, local := hosts[address]; local {
			continue
		}
		// Connecting a UDP socket resolves the kernel's source address without
		// sending a packet. This also handles a LAN routed across subnets.
		probe, err := dialer.DialContext(ctx, "udp", netip.AddrPortFrom(address, 9).String())
		if err != nil {
			if ctx.Err() != nil {
				return networkAddressPair{}, ctx.Err()
			}
			continue
		}
		hostAddress := probe.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		_ = probe.Close()
		host, found := hosts[hostAddress]
		if !found {
			continue
		}
		device := netip.PrefixFrom(address, int(fact.PrefixLength))
		pair := networkAddressPair{hostAddress, address}
		if host.Contains(address) && device.Contains(hostAddress) {
			onLink[pair] = true
		} else if hostAddress.IsPrivate() && address.IsPrivate() {
			routed[pair] = true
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
	listen, source := "127.0.0.1:0", "127.0.0.1"
	request := contracts.ProxyRouteRequest{}
	var intent netplane.Session
	switch device.Platform {
	case "android":
		request.Kind = "reverse"
	case "harmony":
		switch device.Kind {
		case "simulator":
			request.Kind = "direct"
		case "physical":
			request.Kind = "reverse"
		default:
			return nil, errors.New("NETWORK_ROUTE_RUNTIME_REQUIRED")
		}
	case "ios":
		request.Kind = "direct"
		if device.Kind == "physical" {
			if err := principal.Require("control.manual", workspace, true); err != nil {
				return nil, err
			}
			var err error
			intent, err = s.Net.BeginAutomaticOpen(ctx, netplane.Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: principal.ID}, DeviceID: device.DeviceID, Rules: rules})
			if err != nil {
				return nil, err
			}
			var facts []contracts.NativeNetworkInterface
			device, facts, err = s.Authority.NetworkInterfaces(ctx, device, workspace, intent.SessionID, principal.ID)
			if err != nil {
				return nil, &routePreparationError{sessionID: intent.SessionID, cause: err}
			}
			pair, err := iosPacketNetworkAddress(ctx, facts)
			if err != nil {
				return nil, &routePreparationError{sessionID: intent.SessionID, cause: err}
			}
			listen, source = net.JoinHostPort(pair.host.String(), "0"), pair.device.String()
		} else if device.Kind != "simulator" {
			return nil, errors.New("NETWORK_ROUTE_RUNTIME_REQUIRED")
		}
	default:
		return nil, errors.New("NETWORK_ROUTE_PLATFORM_UNSUPPORTED")
	}
	var session netplane.Session
	var err error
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
	if request.Kind == "reverse" {
		// Use this listener's system-assigned port as the device port. The
		// existing route owner must prove it is free; never rebind another owner.
		_, port, splitErr := net.SplitHostPort(session.Address)
		if splitErr != nil {
			return nil, &routePreparationError{sessionID: session.SessionID, cause: splitErr}
		}
		request.DevicePort, err = strconv.ParseInt(port, 10, 64)
		if err != nil {
			return nil, &routePreparationError{sessionID: session.SessionID, cause: err}
		}
	}
	route, err := s.Net.PrepareProxyRoute(ctx, workspace, session.SessionID, device, request)
	if err != nil {
		return nil, &routePreparationError{sessionID: session.SessionID, route: route, cause: err}
	}
	_, err = s.Store.GetInWorkspace(ctx, "network_session", session.SessionID, workspace, &session)
	return session, err
}
