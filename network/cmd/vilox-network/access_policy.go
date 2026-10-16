package main

import (
	"fmt"
	"net"
	"net/http"

	network "vilox.local/network"
)

func newProxyAccessHandler(next http.Handler, bindIP net.IP, token string, clients []string, allowLocalClients, allowAnyClient bool) (http.Handler, error) {
	if bindIP == nil {
		return nil, fmt.Errorf("proxy listener has no IP address")
	}
	if !allowAnyClient {
		return network.ProxyAccess(next, bindIP, token, clients, allowLocalClients)
	}
	if len(clients) != 0 || allowLocalClients {
		return nil, fmt.Errorf("--proxy-allow-any-client cannot be combined with --proxy-client or --proxy-local-clients")
	}
	if !bindIP.IsLoopback() && token != "" && len(token) < 24 {
		return nil, fmt.Errorf("a non-loopback proxy token requires at least 24 characters")
	}
	return network.AuthenticatedProxy(next, token), nil
}
