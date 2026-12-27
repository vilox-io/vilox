package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// upstreamTransport dials through the Mac's current system proxy unless the
// host is local, and trusts system roots plus the workspace's upstream CAs.
func upstreamTransport(tlsConfig *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			policy := currentSystemProxy(req.Context())
			if policy.bypassed(req.URL.Hostname()) {
				return nil, nil
			}
			return policy.forRequest(req)
		},
		ForceAttemptHTTP2: true,
		TLSClientConfig:   tlsConfig,
	}
}

const tunnelHandshakeTimeout = 10 * time.Second

// dialTunnel opens a raw TCP path to address, through the Mac's upstream
// HTTP proxy when one applies, without terminating TLS.
func dialTunnel(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, tunnelHandshakeTimeout)
	defer cancel()
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	policy := currentSystemProxy(ctx)
	if policy.bypassed(host) {
		return dialDirect(ctx, address)
	}
	upstream := policy.https
	if upstream == nil {
		upstream = policy.http
	}
	if upstream != nil {
		return dialHTTPTunnel(ctx, upstream, address)
	}
	// SOCKS is a legal upstream only while Vilox owns the takeover snapshot
	// and it is the original configuration's sole proxy route: macOS presents
	// an enabled SOCKS slot as the cascade fallback after HTTP(S), so a
	// SOCKS-only original would otherwise be silently rerouted direct.
	// Loopback, private and link-local destinations never take this path:
	// they stay direct above, because a workspace host override resolving
	// to a private target must never leave the Mac through an external
	// proxy regardless of which slot owned the route.
	if policy.socks != nil && policy.ownedSocksSnapshot {
		return dialSocksTunnel(ctx, policy.socks, address)
	}
	return dialDirect(ctx, address)
}

// dialDirect reaches the destination without any upstream.
func dialDirect(ctx context.Context, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return dialer.DialContext(ctx, "tcp", address)
}

// dialHTTPTunnel opens a raw TCP path to address through an upstream HTTP
// proxy with CONNECT, without terminating TLS.
func dialHTTPTunnel(ctx context.Context, upstream *url.URL, address string) (net.Conn, error) {
	conn, err := dialDirect(ctx, upstream.Host)
	if err != nil {
		return nil, err
	}
	// DialContext stops watching cancellation once TCP connects. Keep
	// ownership through the response, then detach before returning the tunnel.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err = io.WriteString(conn, "CONNECT "+address+" HTTP/1.1\r\nHost: "+address+"\r\n\r\n"); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		conn.Close()
		response.Body.Close()
		return nil, errors.New("UPSTREAM_PROXY_CONNECT_REJECTED: " + response.Status)
	}
	if !stop() {
		return nil, ctx.Err()
	}
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

// dialSocksTunnel opens a raw TCP path to address through an upstream SOCKS5
// proxy, without terminating TLS. It exists because macOS presents an enabled
// SOCKS slot as the cascade fallback after any enabled manual HTTP(S) proxy;
// when the original configuration had only SOCKS, dropping the slot would
// silently change the user's Mac traffic from proxied to direct while Vilox
// owns the manual slots.
func dialSocksTunnel(ctx context.Context, upstream *url.URL, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(upstream.Host)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, err
	}
	base := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	dialer, err := xproxy.SOCKS5("tcp", net.JoinHostPort(host, strconv.Itoa(port)), nil, base)
	if err != nil {
		return nil, err
	}
	type contextDialer interface {
		DialContext(ctx context.Context, network, address string) (net.Conn, error)
	}
	if contextual, ok := dialer.(contextDialer); ok {
		return contextual.DialContext(ctx, "tcp", address)
	}
	// The SOCKS5 dialer x/net/proxy returns implements ContextDialer; Dial is
	// the documented fallback for custom registrations, with the base dialer's
	// timeout still bounding the blocking connect.
	return xproxy.Dial(ctx, "tcp", address)
}
