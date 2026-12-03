package netplane

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// decrypts reports whether a CONNECT host is inside the listener's decryption
// list. A "*.example.com" entry matches example.com and every subdomain.
func (l *listener) decrypts(host string) bool {
	if l.decryptHosts == nil {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, pattern := range l.decryptHosts {
		pattern = strings.ToLower(pattern)
		if suffix, wildcard := strings.CutPrefix(pattern, "*."); wildcard {
			if host == suffix || strings.HasSuffix(host, "."+suffix) {
				return true
			}
		} else if host == pattern {
			return true
		}
	}
	return false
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
	if upstream == nil || systemProxyBypassed(host) {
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
	done := make(chan struct{}, 2)
	go func() { io.Copy(upstream, source); upstream.Close(); done <- struct{}{} }()
	go func() { io.Copy(source, upstream); source.Close(); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return nil
}
