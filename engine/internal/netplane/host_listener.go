package netplane

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ProbeHostRouteSource asks the kernel which source address a socket would
// use for the peer, without transmitting a packet or changing system routes.
// A nonzero index scopes the probe just like the session listener.
func ProbeHostRouteSource(ctx context.Context, peer netip.Addr, index int) (netip.Addr, error) {
	dialer := net.Dialer{Control: func(network, _ string, socket syscall.RawConn) error {
		return bindHostSocketInterface(network, socket, index)
	}}
	connection, err := dialer.DialContext(ctx, "udp", netip.AddrPortFrom(peer, 9).String())
	if err != nil {
		return netip.Addr{}, err
	}
	defer connection.Close()
	return connection.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap(), nil
}

// Resolve the actual local address, not the default route: a VPN can own a
// more-specific route to a peer on the listener's local network.
func hostListenerInterface(ip net.IP) (int, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	var matches []net.Interface
	for _, candidate := range interfaces {
		addresses, err := candidate.Addrs()
		if err != nil {
			return 0, err
		}
		for _, address := range addresses {
			current, _, err := net.ParseCIDR(address.String())
			if err == nil && current.Equal(ip) {
				matches = append(matches, candidate)
				break
			}
		}
	}
	if len(matches) > 1 {
		return 0, errors.New("NETWORK_LISTENER_INTERFACE_AMBIGUOUS")
	}
	if len(matches) == 0 || matches[0].Index <= 0 || matches[0].Flags&net.FlagUp == 0 {
		return 0, errors.New("NETWORK_LISTENER_INTERFACE_UNAVAILABLE")
	}
	return matches[0].Index, nil
}

func listenHost(ctx context.Context, address string, control func(string, string, syscall.RawConn) error) (net.Listener, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, errors.New("NETWORK_LISTENER_EXPLICIT_IP_REQUIRED")
	}
	network, index := "tcp", 0
	if !ip.IsUnspecified() {
		if ip.To4() != nil {
			network = "tcp4"
		} else {
			network = "tcp6"
		}
		if !ip.IsLoopback() {
			index, err = hostListenerInterface(ip)
			if err != nil {
				return nil, fmt.Errorf("listener %s: %w", address, err)
			}
		}
	}
	config := net.ListenConfig{Control: func(network, address string, socket syscall.RawConn) error {
		if control != nil {
			if err := control(network, address, socket); err != nil {
				return err
			}
		}
		return bindHostSocketInterface(network, socket, index)
	}}
	return config.Listen(ctx, network, address)
}
