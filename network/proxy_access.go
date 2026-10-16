package network

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
)

// ProxyAccess checks the TCP peer before an HTTP request or CONNECT reaches the
// proxy. An allowlist is an explicit alternative for clients without proxy-auth
// support. If a token is configured it is still required, including allowed peers.
func ProxyAccess(next http.Handler, bindIP net.IP, token string, allowedClients []string, allowLocalClients bool) (http.Handler, error) {
	var localAddresses func() ([]net.Addr, error)
	if allowLocalClients {
		localAddresses = net.InterfaceAddrs
	}
	return proxyAccess(next, bindIP, token, allowedClients, localAddresses)
}

func proxyAccess(next http.Handler, bindIP net.IP, token string, allowedClients []string, localAddresses func() ([]net.Addr, error)) (http.Handler, error) {
	if bindIP == nil {
		return nil, fmt.Errorf("proxy listener has no IP address")
	}
	allowed := make(map[netip.Addr]struct{}, len(allowedClients))
	for _, value := range allowedClients {
		address, err := netip.ParseAddr(value)
		if err != nil || address.Zone() != "" || address.IsUnspecified() || address.IsMulticast() {
			return nil, fmt.Errorf("--proxy-client requires an exact unicast IP address, without a CIDR, wildcard or zone")
		}
		allowed[address.Unmap()] = struct{}{}
	}
	if !bindIP.IsLoopback() {
		if token != "" && len(token) < 24 {
			return nil, fmt.Errorf("a non-loopback proxy token requires at least 24 characters")
		}
		if token == "" && len(allowed) == 0 && localAddresses == nil {
			return nil, fmt.Errorf("a non-loopback proxy requires VILOX_PROXY_TOKEN, explicit --proxy-client IPs or --proxy-local-clients")
		}
	}
	authenticated := AuthenticatedProxy(next, token)
	if len(allowed) == 0 && localAddresses == nil {
		return authenticated, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// RemoteAddr is supplied by net/http from the connection. Client-provided
		// Forwarded and X-Forwarded-For headers are never authorization evidence.
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		_, permitted := allowed[peer.Addr().Unmap()]
		if err == nil && !permitted && localAddresses != nil {
			permitted = peer.Addr().IsLoopback()
			if !permitted {
				// Read the current interface addresses for this connection. A removed
				// DHCP address loses access; other hosts on the subnet never gain it.
				addresses, addressErr := localAddresses()
				if addressErr == nil {
					for _, address := range addresses {
						prefix, parseErr := netip.ParsePrefix(address.String())
						if parseErr == nil && prefix.Addr().Unmap() == peer.Addr().Unmap() {
							permitted = true
							break
						}
					}
				}
			}
		}
		if err != nil || !permitted {
			http.Error(w, "Proxy client is not authorized", http.StatusForbidden)
			return
		}
		authenticated.ServeHTTP(w, r)
	}), nil
}
