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

// Both explicit and transparent CONNECT use the same protocol/drain owner.
func (n *Netplane) serveTunnelHTTP(c *boundConn, ctx context.Context, conn net.Conn, handler http.Handler, useH2 bool) (result tunnelHTTPRetirement) {
	retiring := newRetiringTunnelHTTPConn(ctx, conn)
	inputOwner, _ := ctx.Value(tunnelHTTPInputOwnerKey{}).(tunnelHTTPInputOwner)
	application, nativeTLS := conn.(*tlsApplicationConn)
	// Only the untouched ALPN=h2 application reader needs this gate. Plain
	// prior knowledge and the already inspected no-ALPN replay keep their
	// existing handoff, parser ownership and byte inventory.
	nativeH2Probe := useH2 && nativeTLS && application.Conn.ConnectionState().NegotiatedProtocol == "h2" && inputOwner.ingress != nil && inputOwner.ingress.protocol == "tls" && inputOwner.ingress.nativeConnectionID != ""
	if !useH2 {
		retiring.http1 = newHTTP1Retirement(n.captureMemory, c.listener.workspaceID)
		retiring.http1.domainID = inputOwner.domainID
	}
	if inputOwner.ingress != nil && !nativeH2Probe {
		inputOwner.ingress.setLiveHTTPOwner(retiring)
	}
	conn = retiring
	var protocolErr error
	defer func() {
		_ = retiring.Close()
		retiring.freezeRetiredInput()
		result = retiring.retirement()
		result.drainErr = errors.Join(protocolErr, result.drainErr)
		retiring.closeHTTP2Input()
	}()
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
		if in.ProtoMajor == 1 {
			in = retiring.http1HandlerStarted(in)
			defer failUnpublishedRequestAdmission(in)
			defer func() {
				if cause := recover(); cause != nil {
					if cause == http.ErrAbortHandler {
						retiring.http1HandlerAborted()
					}
					panic(cause)
				}
			}()
		}
		if in.ProtoMajor == 2 {
			defer failUnpublishedRequestAdmission(in)
		}
		handler.ServeHTTP(out, in.WithContext(context.WithValue(in.Context(), tunnelHTTPRetirementKey{}, retiring)))
		if in.ProtoMajor == 1 {
			// net/http calls finishRequest only after the handler returns.
			// Abort and Hijack retain their independent retirement facts.
			retiring.http1HandlerReturned()
		}
	})
	defer func() {
		admission.Lock()
		sealed = true
		admission.Unlock()
		protocolHandlers.Wait()
		handlers.Wait()
		retiring.mu.Lock()
		retiring.result.sourceHandlersRetired = true
		retiring.mu.Unlock()
	}()
	serveH2 := func(h2conn net.Conn, upgrade *http.Request, settings []byte) {
		if !retiring.startHTTP2(upgrade != nil) {
			protocolErr = errors.New("HTTP_TUNNEL_ADMISSION_CLOSED")
			return
		}
		retiring.configureHTTP2Input(n.captureMemory, c.listener.workspaceID)
		if nativeH2Probe {
			// ALPN is protocol selection, not an application request. Keep an
			// unused native TLS preconnection in its original probe/lease until
			// it supplies plaintext; ServeConn's preface timer starts at handoff.
			tlsOwner := application.checkpoint
			tlsOwner.setApplicationReader("protocol_probe")
			prefix := inputOwner.ingress.protocolPrefix()
			defer prefix.close()
			var err error
			h2conn, err = probeNativeHTTP2Application(retiring, prefix)
			inputOwner.ingress.setLiveHTTPOwner(retiring)
			tlsOwner.setApplicationReader("http")
			if err != nil {
				if !errors.Is(err, io.EOF) {
					protocolErr = err
				}
				return // the same retirement owner joins the original EOF/error
			}
		}
		locked := &writeConn{Conn: h2conn}
		base := &http.Server{ConnState: func(_ net.Conn, state http.ConnState) { c.connectionState(state) }}
		h2 := &h2server.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20, IdleTimeout: 60 * time.Second, CountError: retiring.http2.countError, RequestContext: retiring.http2RequestContext, FrameRead: retiring.http2.frameRead, FrameProcessed: retiring.http2.frameProcessed}
		if _, direct := ctx.Value(proxyHTTP2IngressKey{}).(*proxyHTTP2Ingress); direct {
			base.MaxHeaderBytes, base.ReadHeaderTimeout = http.DefaultMaxHeaderBytes, 10*time.Second
			h2.MaxDecoderHeaderTableSize = 4096
			retiring.http2Gate = newHTTP2IngressGate(retiring, n.captureMemory, c.listener.workspaceID, base, h2)
		}
		if err := h2server.ConfigureServer(base, h2); err != nil {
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
			if stream1, _ := in.Context().Value(h2cStream1Key{}).(bool); stream1 {
				retiring.http2.upgradeHandlerAdmitted()
			}
			in = in.WithContext(context.WithValue(in.Context(), tunnelHTTP2Key{}, true))
			ownedHandler.ServeHTTP(out, in)
		})
		// Use the configured server. x/net's Go1.27 adapter copies BaseConfig
		// into a separate server, which would detach our shutdown owner.
		h2.ServeConn(locked, &h2server.ServeConnOpts{Context: ctx, Handler: h2Handler, UpgradeRequest: upgrade, Settings: settings})
		// ServeConn may return while a cancelled handler is still unwinding.
		// Join it before the Upgrade body owner releases its retained bytes.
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
		if isTunnelH2CUpgrade(in) && c.explicitProxy == nil && tunnelHTTPUnderlyingTLS(retiring.Conn) == nil {
			in = retiring.http1HandlerStarted(in)
			defer failUnpublishedRequestAdmission(in)
			if err := n.serveH2CUpgrade(c, retiring, out, in, serveH2); err != nil {
				retiring.httpUpgradeFailed(err)
			}
			return
		}
		ownedHandler.ServeHTTP(out, in)
	})
	server := &http.Server{Handler: http1Handler, ConnState: func(_ net.Conn, state http.ConnState) {
		retiring.http1ConnectionState(state)
		c.connectionState(state)
	}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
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
		checkpoint := tlsCheckpointOwner(source)
		if checkpoint == nil {
			// Go TLS may read ahead beyond the current record. Keep unconsumed
			// records in the original replay/source so retirement's raw drain
			// can observe them even after TLS has accepted close_notify.
			source = newTLSRecordBoundaryConn(source, t.id)
			checkpoint = tlsCheckpointOwner(source)
		}
		t.setLiveTLSOwner(checkpoint)
		t.mu.Lock()
		t.tlsRecordBoundaries = true
		t.mu.Unlock()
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
			if proof == nil {
				proof = t.initialTLSHandshakeEOF(tlsConn, err)
			}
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
		application := newTLSApplicationConn(t.ctx, tlsConn, checkpoint)
		conn, useH2 = application, tlsConn.ConnectionState().NegotiatedProtocol == "h2"
		if t.nativeConnectionID != "" && tlsConn.ConnectionState().NegotiatedProtocol == "" {
			prefix := t.protocolPrefix()
			defer prefix.close()
			var httpProtocol bool
			checkpoint.setApplicationReader("protocol_probe")
			conn, httpProtocol, useH2 = t.inspectTLSApplication(application, prefix)
			if !httpProtocol {
				checkpoint.setApplicationReader("opaque")
				return t.relayOpaque(conn, transportLayerTLSApplication, tlsConn)
			}
			checkpoint.setApplicationReader("http")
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
	httpContext := context.WithValue(t.ctx, tunnelHTTPInputOwnerKey{}, tunnelHTTPInputOwner{domainID: t.id, ingress: t})
	retirement := t.n.serveTunnelHTTP(t.c, httpContext, conn, handler, useH2)
	t.mu.Lock()
	t.httpRetirement = &retirement
	t.mu.Unlock()
	if retirement.drainErr != nil {
		terminal = "transparent_http_drain_failed"
	}
	if retirement.actualCloseErr != nil {
		t.c.recordSourceFailure(errors.Join(errors.New("TRANSPARENT_SOURCE_CLOSE_UNCONFIRMED"), retirement.actualCloseErr))
	}

	return
}

// Preserve the exact stream and partial/error results while preventing TLS
// read-ahead across records. This is framing for observation, not TLS validation:
// the standard TLS owner still validates every header and decrypted record.
type tlsRecordBoundaryConn struct {
	net.Conn
	checkpoint *tlsInputCheckpoint
	header     [5]byte
	headerN    int
	remaining  int
}

func newTLSRecordBoundaryConn(conn net.Conn, sourceID string) *tlsRecordBoundaryConn {
	return &tlsRecordBoundaryConn{Conn: conn, checkpoint: newTLSInputCheckpoint(sourceID)}
}

func (c *tlsRecordBoundaryConn) Read(raw []byte) (int, error) {
	// A zero-size Read is not an input demand and cannot acknowledge a cut.
	if len(raw) == 0 {
		return c.Conn.Read(raw)
	}
	limit := c.remaining
	if c.headerN < len(c.header) {
		limit = len(c.header) - c.headerN
	}
	ticket, gate, deadline := c.checkpoint.beginWireRead(c.headerN == 0 && c.remaining == 0)
	waitTLSInputGate(gate, deadline)
	n, err := c.Conn.Read(raw[:min(len(raw), limit)])
	if c.headerN < len(c.header) {
		c.headerN += copy(c.header[c.headerN:], raw[:n])
		if c.headerN == len(c.header) {
			c.remaining = int(c.header[3])<<8 | int(c.header[4])
		}
	} else {
		c.remaining -= n
	}
	complete := c.headerN == len(c.header) && c.remaining == 0
	if complete {
		c.headerN = 0
	}
	c.checkpoint.endWireRead(ticket, raw[:n], err, complete)
	return n, err
}

func (c *tlsRecordBoundaryConn) SetReadDeadline(deadline time.Time) error {
	return c.checkpoint.changeReadDeadline(deadline, func() error { return c.Conn.SetReadDeadline(deadline) })
}

func (c *tlsRecordBoundaryConn) SetDeadline(deadline time.Time) error {
	return c.checkpoint.changeReadDeadline(deadline, func() error { return c.Conn.SetDeadline(deadline) })
}

func (c *tlsRecordBoundaryConn) Close() error {
	c.checkpoint.invalidate("TLS_CHECKPOINT_SOURCE_CLOSED", true)
	return c.Conn.Close()
}
