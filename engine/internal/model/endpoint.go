package model

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ipResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

func loopbackName(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
func validateEndpoint(c Config, localOnly bool) (*url.URL, bool, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, false, errors.New("MODEL_ENDPOINT_INVALID")
	}
	if c.Provider != "local" && c.Provider != "openai" && c.Provider != "anthropic" && c.Provider != "typesafe" && c.Provider != "rapidocr" {
		return nil, false, errors.New("MODEL_PROVIDER_INVALID")
	}
	local := c.Provider == "local" || localOnly
	if local && !loopbackName(u.Hostname()) {
		return nil, false, errors.New("MODEL_LOCAL_DESTINATION_REQUIRED")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, false, errors.New("MODEL_TLS_REQUIRED")
	}
	return u, local, nil
}

func resolveLoopback(ctx context.Context, resolver ipResolver, host string) ([]net.IPAddr, error) {
	if !loopbackName(host) {
		return nil, errors.New("MODEL_LOCAL_DESTINATION_REQUIRED")
	}
	addresses := []net.IPAddr{}
	if ip := net.ParseIP(host); ip != nil {
		addresses = append(addresses, net.IPAddr{IP: ip})
	} else {
		var err error
		addresses, err = resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, errors.New("MODEL_LOCAL_RESOLUTION_FAILED")
		}
	}
	if len(addresses) == 0 {
		return nil, errors.New("MODEL_LOCAL_RESOLUTION_FAILED")
	}
	for _, address := range addresses {
		if address.Zone != "" || address.IP == nil || !address.IP.IsLoopback() {
			return nil, errors.New("MODEL_LOCAL_RESOLUTION_ESCAPED")
		}
	}
	return addresses, nil
}

func (g *Gateway) newHTTPClient(c Config, localOnly bool) (*http.Client, error) {
	u, local, err := validateEndpoint(c, localOnly)
	if err != nil {
		return nil, err
	}
	resolver := g.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: g.tlsRoots},
		MaxIdleConns: 16, MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true}
	if local {
		expected := u.Hostname()
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || !strings.EqualFold(host, expected) {
				return nil, errors.New("MODEL_LOCAL_DIAL_TARGET_CHANGED")
			}
			ips, err := resolveLoopback(ctx, resolver, host)
			if err != nil {
				return nil, err
			}
			var last error
			for _, ip := range ips {
				conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if err != nil {
					last = err
					continue
				}
				peer, ok := conn.RemoteAddr().(*net.TCPAddr)
				if !ok || !peer.IP.IsLoopback() {
					conn.Close()
					return nil, errors.New("MODEL_LOCAL_PEER_ESCAPED")
				}
				return conn, nil
			}
			return nil, last
		}
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
