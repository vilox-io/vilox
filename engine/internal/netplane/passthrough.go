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
	"time"
)

// upstreamTransport dials through the Mac's current system proxy unless the
// host is local, and trusts system roots plus the workspace's upstream CAs.
func upstreamTransport(tlsConfig *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			policy := currentSystemProxy(req.Context())
			if systemProxyBypassed(req.URL.Hostname(), policy.exceptions) {
				return nil, nil
			}
			return policy.forRequest(req)
		},
		ForceAttemptHTTP2: true,
		TLSClientConfig:   tlsConfig,
	}
}

// dialTunnel opens a raw TCP path to address, through the Mac's upstream
// HTTP proxy when one applies, without terminating TLS.
func dialTunnel(ctx context.Context, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	policy := currentSystemProxy(ctx)
	upstream := policy.https
	if upstream == nil {
		upstream = policy.http
	}
	if upstream == nil || systemProxyBypassed(host, policy.exceptions) {
		return dialer.DialContext(ctx, "tcp", address)
	}
	conn, err := dialer.DialContext(ctx, "tcp", upstream.Host)
	if err != nil {
		return nil, err
	}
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
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		conn.Close()
		return nil, errors.New("UPSTREAM_PROXY_CONNECT_REJECTED: " + response.Status)
	}
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

// passthrough relays an undecrypted tunnel until either side closes.
func passthrough(ctx context.Context, source net.Conn, address string) error {
	upstream, err := dialTunnel(ctx, address)
	if err != nil {
		return err
	}
	defer upstream.Close()
	relayTunnel(ctx, source, upstream)
	return nil
}
