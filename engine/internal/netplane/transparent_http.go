package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/http2"
)

type transparentProxyFormKey struct{}

func (t *transparentIngress) transparentHTTPHandler(useH2 bool) http.Handler {
	if t.protocol == "http" && !useH2 {
		// Absolute-form requests address the original HTTP proxy. Keep that
		// hop and request-target form instead of sending origin-form to it.
		proxy := &url.URL{Scheme: "http", Host: t.original.String()}
		t.transport.Proxy = func(request *http.Request) (*url.URL, error) {
			if form, _ := request.Context().Value(transparentProxyFormKey{}).(bool); form {
				return proxy, nil
			}
			return nil, nil
		}
	}
	return http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		if t.protocol == "http" && !useH2 && (in.ProtoMajor != 1 || httpguts.HeaderValuesContainsToken(in.Header.Values("Upgrade"), "h2c")) {
			_ = t.gap("transparent_h2c_unsupported")
			out.Header().Set("Connection", "close")
			out.Header().Set("X-Vilox-Error", "TRANSPARENT_H2C_UNSUPPORTED")
			http.Error(out, "TRANSPARENT_H2C_UNSUPPORTED", http.StatusHTTPVersionNotSupported)
			return
		}
		proxyForm := t.protocol == "http" && !useH2 && (in.Method == http.MethodConnect || in.URL.IsAbs())
		if in.Method != http.MethodConnect && !in.URL.IsAbs() {
			in.URL.Scheme = "http"
			if t.protocol == "tls" {
				in.URL.Scheme = "https"
			}
			in.URL.Host = in.Host
		}
		ctx := context.WithValue(in.Context(), transparentRequestKey{}, t)
		in = in.WithContext(context.WithValue(ctx, transparentProxyFormKey{}, proxyForm))
		t.requests.Add(1)
		t.n.forward(t.l, t.c, out, in)
	})
}

// Peek only while the bytes can still be the HTTP/2 client preface. Ordinary
// HTTP/1 requests need not fill 24 bytes, and neither protocol loses read-ahead.
func tunnelHTTP2PriorKnowledge(reader *bufio.Reader) (bool, error) {
	for length := 1; length <= len(http2.ClientPreface); length++ {
		prefix, err := reader.Peek(length)
		if err != nil {
			return false, err
		}
		if string(prefix) != http2.ClientPreface[:length] {
			return false, nil
		}
	}
	return true, nil
}

// Both explicit and transparent CONNECT use the same protocol/drain owner.
func (n *Netplane) serveTunnelHTTP(c *boundConn, ctx context.Context, conn net.Conn, handler http.Handler, useH2 bool) (result tunnelHTTPRetirement) {
	retiring := newRetiringTunnelHTTPConn(ctx, conn)
	if !useH2 {
		retiring.http1 = newHTTP1Retirement(n.captureMemory, c.listener.workspaceID)
	}
	conn = retiring
	var protocolErr error
	defer func() {
		_ = retiring.Close()
		result = retiring.retirement()
		result.drainErr = errors.Join(protocolErr, result.drainErr)
	}()
	var admission sync.Mutex
	var handlers sync.WaitGroup
	sealed := false
	ownedHandler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		admission.Lock()
		if sealed {
			admission.Unlock()
			return
		}
		handlers.Add(1)
		admission.Unlock()
		defer handlers.Done()
		if !useH2 {
			retiring.http1HandlerStarted(in)
		}
		handler.ServeHTTP(out, in.WithContext(context.WithValue(in.Context(), tunnelHTTPRetirementKey{}, retiring)))
		if !useH2 {
			// net/http calls finishRequest only after the handler returns.
			// Panic and Hijack retain their existing independent retirement.
			retiring.http1HandlerReturned()
		}
	})
	defer func() {
		admission.Lock()
		sealed = true
		admission.Unlock()
		handlers.Wait()
	}()
	if useH2 {
		retiring.http2 = newHTTP2Retirement()
		locked := &writeConn{Conn: conn}
		base := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }}
		h2 := &http2.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20, IdleTimeout: 60 * time.Second, CountError: retiring.http2.countError}
		if err := http2.ConfigureServer(base, h2); err != nil {
			protocolErr = errors.New("HTTP_TUNNEL_PROTOCOL_SETUP_FAILED")
			return
		}
		c.mu.Lock()
		if c.draining {
			c.mu.Unlock()
			protocolErr = errors.New("HTTP_TUNNEL_ADMISSION_CLOSED")
			return
		}
		c.h2Done = make(chan struct{})
		done := c.h2Done
		c.mu.Unlock()
		defer close(done)
		h2Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			// Handler entry proves ServeConn registered with this configured
			// server; publishing before registration can lose a concurrent stop.
			c.mu.Lock()
			c.h2 = base
			draining := c.draining
			c.mu.Unlock()
			if draining {
				c.goAway()
			}
			ownedHandler.ServeHTTP(out, in)
		})
		// Use the configured server. x/net's Go1.27 adapter copies BaseConfig
		// into a separate server, which would detach our shutdown owner.
		h2.ServeConn(locked, &http2.ServeConnOpts{Context: ctx, Handler: h2Handler})
		return
	}
	server := &http.Server{Handler: ownedHandler, ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	_ = server.Serve(&oneListener{conn: conn, done: make(chan struct{})})
	return
}

// Raw owned service routes and native CONNECT share one HTTP and protocol owner.
func (t *transparentIngress) serveHTTP(source net.Conn) (terminal string) {
	terminal = "tunnel_not_established"
	conn := net.Conn(source)
	useH2 := false
	if t.protocol == "tls" {
		// A native TLS carrier has no HTTP contract. Inspect ClientHello before
		// writing a synthetic TLS response; non-HTTP ALPN and unparsed TLS stay
		// on their original encrypted byte stream. Owned HTTP service routes
		// already supply their protocol contract and retain the existing path.
		if t.nativeConnectionID != "" {
			prefix := t.protocolPrefix()
			defer prefix.close()
			var httpCandidate bool
			source, httpCandidate = t.inspectTLSHello(source, prefix)
			if !httpCandidate {
				return t.relayOpaque(source, transportLayerTCP, nil)
			}
		}
		config := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			// CloseIdleConnections may initialize HTTP/2 and clone this config.
			// Serialize the only ServerName write before transport retirement.
			t.mu.Lock()
			if t.closed {
				t.mu.Unlock()
				return nil, context.Canceled
			}
			t.serverName = hello.ServerName
			name := hello.ServerName
			if name == "" {
				name = t.original.Addr().String()
				if t.connectChannel != nil {
					// The numeric destination still identifies the original proxy;
					// CONNECT's accepted authority identifies the tunneled peer.
					name = t.connectChannel.host
				}
			} else if !validEnvironmentHost(name) {
				t.mu.Unlock()
				return nil, errors.New("TRANSPARENT_SERVER_NAME_INVALID")
			}
			if t.upstreamAddress == "" {
				t.transport.TLSClientConfig.ServerName = name
			}
			t.mu.Unlock()
			return t.l.CA.Leaf(name)
		}}
		if t.wire != nil {
			// Go TLS may read ahead beyond the current record. Keep unconsumed
			// records in the original replay/source so retirement's raw drain
			// can observe them even after TLS has accepted close_notify.
			source = &tlsRecordBoundaryConn{Conn: source}
			t.mu.Lock()
			t.tlsRecordBoundaries = true
			t.mu.Unlock()
		}
		tlsConn := tls.Server(source, config)
		if err := tlsConn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if proof, err := handshakeTLSBeforeHTTP(t.ctx, tlsConn, t.id); err != nil {
			state := tlsConn.ConnectionState()
			t.mu.Lock()
			t.tlsHandshakeError, t.tlsHandshakeComplete = err.Error(), state.HandshakeComplete
			t.mu.Unlock()
			terminal = "transparent_tls_handshake_failed"
			// Publish at the failed handshake owner, without consuming gapOnce:
			// subsequent capture cancellation or cleanup loss remains effective.
			if proof != nil && t.appendGap("transparent_http_capture_incomplete", proof) == nil {
				t.mu.Lock()
				t.tlsPreapplicationPublished = true
				t.mu.Unlock()
			}
			return
		}
		if err := tlsConn.SetDeadline(time.Time{}); err != nil {
			return
		}
		t.mu.Lock()
		t.tlsHandshakeComplete = true
		t.mu.Unlock()
		if err := t.event("network.tls_completed", "open", ""); err != nil {
			return
		}
		conn, useH2 = tlsConn, tlsConn.ConnectionState().NegotiatedProtocol == "h2"
		if t.nativeConnectionID != "" && tlsConn.ConnectionState().NegotiatedProtocol == "" {
			prefix := t.protocolPrefix()
			defer prefix.close()
			var httpProtocol bool
			conn, httpProtocol, useH2 = t.inspectTLSApplication(tlsConn, prefix)
			if !httpProtocol {
				return t.relayOpaque(conn, transportLayerTLSApplication, tlsConn)
			}
		}
	} else {
		if err := source.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		reader := bufio.NewReader(source)
		var err error
		useH2, err = tunnelHTTP2PriorKnowledge(reader)
		if err != nil {
			terminal = "transparent_http_protocol_read_failed"
			_ = t.gap(terminal)
			return
		}
		if err := source.SetReadDeadline(time.Time{}); err != nil {
			return
		}
		conn = &bufferedConn{Conn: source, reader: reader}
		if useH2 {
			// Prior knowledge must remain HTTP/2 to the original destination;
			// enabling HTTP/1 here would silently downgrade the cleartext hop.
			t.mu.Lock()
			if t.closed {
				t.mu.Unlock()
				return
			}
			t.transport.Protocols = new(http.Protocols)
			t.transport.Protocols.SetUnencryptedHTTP2(true)
			t.mu.Unlock()
		}
	}
	terminal = ""
	handler := t.transparentHTTPHandler(useH2)
	retirement := t.n.serveTunnelHTTP(t.c, t.ctx, conn, handler, useH2)
	t.mu.Lock()
	t.httpRetirement = &retirement
	t.mu.Unlock()
	if retirement.drainErr != nil {
		terminal = "transparent_http_drain_failed"
	}
	if retirement.actualCloseErr != nil {
		t.c.binding.recordCleanupFailure(errors.Join(errors.New("TRANSPARENT_SOURCE_CLOSE_UNCONFIRMED"), retirement.actualCloseErr))
	}

	return
}

// Preserve the exact stream and partial/error results while preventing TLS
// read-ahead across records. This is framing for observation, not TLS validation:
// the standard TLS owner still validates every header and decrypted record.
type tlsRecordBoundaryConn struct {
	net.Conn
	header    [5]byte
	headerN   int
	remaining int
}

func (c *tlsRecordBoundaryConn) Read(raw []byte) (int, error) {
	limit := c.remaining
	if c.headerN < len(c.header) {
		limit = len(c.header) - c.headerN
	}
	n, err := c.Conn.Read(raw[:min(len(raw), limit)])
	if c.headerN < len(c.header) {
		c.headerN += copy(c.header[c.headerN:], raw[:n])
		if c.headerN == len(c.header) {
			c.remaining = int(c.header[3])<<8 | int(c.header[4])
		}
	} else {
		c.remaining -= n
	}
	if c.headerN == len(c.header) && c.remaining == 0 {
		c.headerN = 0
	}
	return n, err
}
