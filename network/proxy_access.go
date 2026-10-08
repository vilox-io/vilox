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
func ProxyAccess(next http.Handler, bindIP net.IP, token string, allowedClients []string) (http.Handler, error) {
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
		if token == "" && len(allowed) == 0 {
			return nil, fmt.Errorf("a non-loopback proxy requires VELA_PROXY_TOKEN or at least one explicit --proxy-client IP")
		}
	}
	authenticated := AuthenticatedProxy(next, token)
	if len(allowed) == 0 {
		return authenticated, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// RemoteAddr is supplied by net/http from the connection. Client-provided
		// Forwarded and X-Forwarded-For headers are never authorization evidence.
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		_, permitted := allowed[peer.Addr().Unmap()]
		if err != nil || !permitted {
			http.Error(w, "Proxy client is not authorized", http.StatusForbidden)
			return
		}
		authenticated.ServeHTTP(w, r)
	}), nil
}
