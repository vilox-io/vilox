package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"
)

func webSocketUpgrade(r *http.Request) bool {
	if r == nil || r.ProtoMajor != 1 || r.Method != http.MethodGet {
		return false
	}
	return httpguts.HeaderValuesContainsToken(r.Header.Values("Connection"), "upgrade") &&
		httpguts.HeaderValuesContainsToken(r.Header.Values("Upgrade"), "websocket")
}

func upstreamTarget(requestURL *url.URL, scheme string, environment *networkEnvironment) (address, serverName, authority string) {
	if environment != nil {
		if address, serverName, authority, overridden := overriddenUpstream(requestURL, scheme, environment); overridden {
			return address, serverName, authority
		}
	}
	return dialAddress(requestURL, scheme), requestURL.Hostname(), requestURL.Host
}

func dialAddress(requestURL *url.URL, scheme string) string {
	port := requestURL.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(requestURL.Hostname(), port)
}

// overriddenUpstream applies a workspace host override: only the dial IP
// changes, while the original authority and TLS validation name stay.
func overriddenUpstream(requestURL *url.URL, scheme string, environment *networkEnvironment) (address, serverName, authority string, overridden bool) {
	host := requestURL.Hostname()
	target, ok := environment.hosts[strings.ToLower(host)]
	if !ok {
		return "", "", "", false
	}
	port := requestURL.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(target.String(), port), host, requestURL.Host, true
}

func (n *Netplane) tunnelWebSocket(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint,
	flow *Flow, started time.Time, environment *networkEnvironment) {
	if !webSocketUpgrade(r) {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return
	}
	address, serverName, authority := upstreamTarget(r.URL, scheme, environment)
	ctx, cancel := context.WithTimeout(r.Context(), tunnelHandshakeTimeout)
	defer cancel()
	upstream, err := dialTunnel(ctx, address)
	if err != nil {
		if flow != nil {
			flow.Error = "upstream_error"
			n.finishFlow(ep, flow, started, "")
		}
		panic(http.ErrAbortHandler)
	}
	owned := ep.ownConn(upstream)
	if owned == nil {
		if flow != nil {
			flow.Incomplete = true
			n.finishFlow(ep, flow, started, "capture_endpoint_closed")
		}
		panic(http.ErrAbortHandler)
	}
	upstream = owned
	defer owned.Close()
	stop := context.AfterFunc(ctx, func() { _ = owned.Close() })
	defer stop()
	if scheme == "https" {
		tlsConfig, err := upstreamTLSClientConfig(environment)
		if err != nil {
			if flow != nil {
				flow.Error = "upstream_tls_config_error"
				n.finishFlow(ep, flow, started, "")
			}
			panic(http.ErrAbortHandler)
		}
		tlsConfig.ServerName = serverName
		tlsConfig.NextProtos = []string{"http/1.1"}
		secure := tls.Client(upstream, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			if flow != nil {
				flow.Error = upstreamFailure(err, true)
				n.finishFlow(ep, flow, started, "")
			}
			panic(http.ErrAbortHandler)
		}
		upstream = secure
	}
	headers := r.Header.Clone()
	headers.Del("Proxy-Connection")
	headers.Del("Proxy-Authorization")
	headers.Set("Host", authority)
	if err := writeWebSocketRequest(upstream, r, headers, authority); err != nil {
		if flow != nil {
			flow.Error = "upstream_error"
			n.finishFlow(ep, flow, started, "")
		}
		panic(http.ErrAbortHandler)
	}
	reader := bufio.NewReader(upstream)
	response, err := http.ReadResponse(reader, r)
	stopped := stop()
	cancel()
	if err != nil || !stopped {
		if flow != nil {
			flow.Error = "upstream_error"
			n.finishFlow(ep, flow, started, "")
		}
		panic(http.ErrAbortHandler)
	}
	if flow != nil {
		flow.Status = int64(response.StatusCode)
		flow.ResponseHeaders = headerMap(response.Header)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		defer response.Body.Close()
		for name, values := range response.Header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.WriteHeader(response.StatusCode)
		if flow == nil {
			_, _ = io.Copy(w, response.Body)
			return
		}
		raw, truncated, err := copyCaptureBody(w, response.Body)
		flow.Truncated = flow.Truncated || truncated
		if err != nil {
			flow.Incomplete = true
			flow.Error = "response_incomplete"
		}
		captureResponseBody(flow, raw, response.Header.Get("Content-Encoding"))
		n.finishFlow(ep, flow, started, "")
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		if flow != nil {
			flow.Error = "websocket_hijack_unavailable"
			n.finishFlow(ep, flow, started, "")
		}
		http.Error(w, "websocket hijack unavailable", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		if flow != nil {
			flow.Error = "websocket_hijack_failed"
			n.finishFlow(ep, flow, started, "")
		}
		return
	}
	defer client.Close()
	if err := writeWebSocketResponse(buffered, response); err != nil {
		if flow != nil {
			n.finishFlow(ep, flow, started, "")
		}
		return
	}
	if flow != nil {
		n.finishFlow(ep, flow, started, "")
	}
	relayTunnel(owned.ctx, &bufferedConn{Conn: client, reader: buffered.Reader}, &bufferedConn{Conn: upstream, reader: reader})
}

func writeWebSocketRequest(writer io.Writer, r *http.Request, headers http.Header, authority string) error {
	if _, err := fmt.Fprintf(writer, "%s %s HTTP/1.1\r\nHost: %s\r\n", r.Method, r.URL.RequestURI(), authority); err != nil {
		return err
	}
	for name, values := range headers {
		if strings.EqualFold(name, "Host") {
			continue
		}
		for _, value := range values {
			if _, err := fmt.Fprintf(writer, "%s: %s\r\n", name, value); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(writer, "\r\n")
	return err
}

func writeWebSocketResponse(writer *bufio.ReadWriter, response *http.Response) error {
	if _, err := fmt.Fprintf(writer, "HTTP/1.1 %s\r\n", response.Status); err != nil {
		return err
	}
	for name, values := range response.Header {
		for _, value := range values {
			if _, err := fmt.Fprintf(writer, "%s: %s\r\n", name, value); err != nil {
				return err
			}
		}
	}
	if _, err := io.WriteString(writer, "\r\n"); err != nil {
		return err
	}
	return writer.Flush()
}

func relayTunnel(ctx context.Context, client, upstream net.Conn) {
	closeBoth := sync.OnceFunc(func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	relay := func(dst, src net.Conn) {
		// A clean EOF ends this direction only. The peer may still be
		// sending the response, including buffered bytes after an upgrade.
		if _, err := io.Copy(dst, src); err != nil || !closeTunnelWrite(dst) {
			closeBoth()
		}
	}
	var sending sync.WaitGroup
	sending.Go(func() { relay(upstream, client) })
	relay(client, upstream)
	sending.Wait()
	closeBoth()
}

func closeTunnelWrite(conn net.Conn) bool {
	switch c := conn.(type) {
	case interface{ CloseWrite() error }:
		return c.CloseWrite() == nil
	case *bufferedConn:
		return closeTunnelWrite(c.Conn)
	case *notifyConn:
		return closeTunnelWrite(c.Conn)
	case *captureConn:
		return closeTunnelWrite(c.Conn)
	default:
		return false
	}
}
