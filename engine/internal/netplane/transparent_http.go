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

	"golang.org/x/net/http2"
	h2server "golang.org/x/net/viloxhttp2server"
)

type transparentProxyFormKey struct{}

func (t *transparentIngress) transparentHTTPHandler(useH2 bool) http.Handler {
	if t.protocol == "http" && !useH2 {
		// Absolute-form requests address the original HTTP proxy. Keep that
		// hop and request-target form instead of sending origin-form to it.
		proxy := &url.URL{Scheme: "http", Host: t.endpoint()}
		t.transport.Proxy = func(request *http.Request) (*url.URL, error) {
			if form, _ := request.Context().Value(transparentProxyFormKey{}).(bool); form {
				return proxy, nil
			}
			return nil, nil
		}
	}
	return http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		h2, _ := in.Context().Value(tunnelHTTP2Key{}).(bool)
		if t.protocol == "http" && h2 {
			if err := t.enableHTTP2Transport(); err != nil {
				panic(http.ErrAbortHandler)
			}
		}
		proxyForm := t.protocol == "http" && !h2 && (in.Method == http.MethodConnect || in.URL.IsAbs())
		if in.Method != http.MethodConnect && !in.URL.IsAbs() {
			in.URL.Scheme = "http"
			if t.protocol == "tls" {
				in.URL.Scheme = "https"
			}
			in.URL.Host = in.Host
		}
		ctx := context.WithValue(in.Context(), transparentRequestKey{}, t)
		in = in.WithContext(context.WithValue(ctx, transparentProxyFormKey{}, proxyForm))
		defer func() {
			if err := retireUnusedGateway(in); err != nil {
				t.c.recordSourceFailure(err)
				_ = t.gap("transparent_gateway_retirement_failed")
			}
		}()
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

// Both explicit and transparent CONNECT use the same protocol owner.
func (n *Netplane) serveTunnelHTTP(c *boundConn, ctx context.Context, conn net.Conn, handler http.Handler, useH2 bool) {
	var admission sync.Mutex
	var handlers sync.WaitGroup
	var protocolHandlers sync.WaitGroup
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
		handler.ServeHTTP(out, in)
	})
	serveH2 := func(h2conn net.Conn, upgrade *http.Request, settings []byte) {
		locked := &writeConn{Conn: h2conn}
		base := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }}
		h2 := &h2server.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20, IdleTimeout: 60 * time.Second}
		if _, direct := ctx.Value(proxyHTTP2IngressKey{}).(*proxyHTTP2Ingress); direct {
			base.MaxHeaderBytes, base.ReadHeaderTimeout = http.DefaultMaxHeaderBytes, 10*time.Second
			h2.MaxDecoderHeaderTableSize = 4096
		}
		if err := h2server.ConfigureServer(base, h2); err != nil {
			return
		}
		c.mu.Lock()
		if c.draining {
			c.mu.Unlock()
			return
		}
		c.h2Done = make(chan struct{})
		done := c.h2Done
		c.mu.Unlock()
		defer close(done)
		h2Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			c.mu.Lock()
			c.h2 = base
			draining := c.draining
			c.mu.Unlock()
			if draining {
				c.goAway()
			}
			in = in.WithContext(context.WithValue(in.Context(), tunnelHTTP2Key{}, true))
			ownedHandler.ServeHTTP(out, in)
		})
		h2.ServeConn(locked, &h2server.ServeConnOpts{Context: ctx, Handler: h2Handler, UpgradeRequest: upgrade, Settings: settings})
		admission.Lock()
		sealed = true
		admission.Unlock()
		handlers.Wait()
	}
	if useH2 {
		serveH2(conn, nil, nil)
		return
	}
	http1Handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		admission.Lock()
		if sealed {
			admission.Unlock()
			return
		}
		protocolHandlers.Add(1)
		admission.Unlock()
		defer protocolHandlers.Done()
		if isTunnelH2CUpgrade(in) && c.explicitProxy == nil && tunnelTLSUnderlying(conn) == nil {
			if err := n.serveH2CUpgrade(c, out, in, serveH2); err != nil {
				out.Header().Set("Connection", "close")
				http.Error(out, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			}
			return
		}
		ownedHandler.ServeHTTP(out, in)
	})
	server := &http.Server{Handler: http1Handler, ConnState: func(_ net.Conn, state http.ConnState) {
		c.connectionState(state)
	}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	_ = server.Serve(&oneListener{conn: conn, done: make(chan struct{})})
	admission.Lock()
	sealed = true
	admission.Unlock()
	protocolHandlers.Wait()
	handlers.Wait()
}

func tunnelTLSUnderlying(conn net.Conn) *tls.Conn {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *protocolReplayConn:
			conn = typed.Conn
		case *transparentSourceConn:
			conn = typed.Conn
		case *tls.Conn:
			return typed
		default:
			return nil
		}
	}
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
			t.mu.Lock()
			if t.closed {
				t.mu.Unlock()
				return nil, context.Canceled
			}
			t.serverName = hello.ServerName
			name := hello.ServerName
			if name == "" {
				name = t.endpointHost()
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
		tlsConn := tls.Server(source, config)
		if err := tlsConn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if err := tlsConn.HandshakeContext(t.ctx); err != nil {
			state := tlsConn.ConnectionState()
			t.mu.Lock()
			t.tlsHandshakeError, t.tlsHandshakeComplete = err.Error(), state.HandshakeComplete
			t.mu.Unlock()
			terminal = "transparent_tls_handshake_failed"
			_ = t.gap("transparent_http_capture_incomplete")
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
			conn, httpProtocol, useH2 = t.inspectTLSApplication(conn, prefix)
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
			if err := t.enableHTTP2Transport(); err != nil {
				return
			}
		}
	}
	return t.serveHTTPInput(conn, useH2)
}

func (t *transparentIngress) serveHTTPInput(conn net.Conn, useH2 bool) (terminal string) {
	handler := t.transparentHTTPHandler(useH2)
	t.n.serveTunnelHTTP(t.c, t.ctx, conn, handler, useH2)
	return
}
