package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http/httpguts"
)

const transparentProtocolHeader = "Vilox-Tunnel-Protocol"
const transparentConnectionHeader = "Vilox-Tunnel-Connection-Id"

type transparentRequestKey struct{}

// A transparent ingress stays inside the accepted listener/binding producer.
// Its private transport cannot pool one original destination with another.
type transparentIngress struct {
	n                  *Netplane
	l                  *listener
	c                  *boundConn
	id                 string
	nativeConnectionID string
	protocol           string
	original           netip.AddrPort
	serverName         string
	upstreamAddress    string
	transport          *http.Transport
	ctx                context.Context
	cancel             context.CancelFunc
	mu                 sync.Mutex
	closed             bool
	upstream           map[*transparentUpstreamConn]bool
	closeOnce          sync.Once
	closeDone          chan struct{}
	closeErr           error
	gapOnce            sync.Once
	gapErr             error
	dials              sync.WaitGroup
	requests           atomic.Int64
	readBytes          atomic.Int64
	writeBytes         atomic.Int64

	tlsHandshakeError          string
	tlsHandshakeComplete       bool
	tlsPreapplicationPublished bool
	httpRetirement             *tunnelHTTPRetirement
	opaqueLayer                string
	opaqueTLS                  *opaqueTLSLayer
	lastDialDestination        string
	lastDialAttemptDestination string
	dialFallbackReason         string
	dialFallbackHost           string
	dialFallbackSelected       string
}

func transparentTarget(r *http.Request) (string, netip.AddrPort, error) {
	values := r.Header.Values(transparentProtocolHeader)
	if len(values) != 1 || values[0] != "http" && values[0] != "tls" && values[0] != "opaque" {
		return "", netip.AddrPort{}, errors.New("TRANSPARENT_PROTOCOL_INVALID")
	}
	target, err := netip.ParseAddrPort(r.URL.Host)
	if err != nil || target.Port() == 0 || target.Addr().Zone() != "" {
		return "", netip.AddrPort{}, errors.New("TRANSPARENT_ORIGINAL_DESTINATION_REQUIRED")
	}
	return values[0], target, nil
}

func newTransparentIngress(n *Netplane, l *listener, c *boundConn, protocol string, target netip.AddrPort) *transparentIngress {
	ctx, cancel := context.WithCancel(c.binding.ctx)
	t := &transparentIngress{n: n, l: l, c: c, id: store.ID("tunnel"), protocol: protocol, original: target,
		ctx: ctx, cancel: cancel, upstream: map[*transparentUpstreamConn]bool{}, closeDone: make(chan struct{})}
	t.transport = c.binding.Transport.Clone()
	t.transport.Proxy = nil
	t.transport.DialContext = t.dial
	t.transport.DialTLSContext = nil
	if t.transport.TLSClientConfig == nil {
		t.transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return t
}

func (t *transparentIngress) destination(authority string) (string, string) {
	if t.upstreamAddress != "" {
		return t.upstreamAddress, ""
	}
	host := (&url.URL{Host: authority}).Hostname()
	if t.protocol == "tls" && t.serverName != "" {
		host = t.serverName
	}
	if replacement, ok := t.c.binding.environment.hosts[strings.ToLower(host)]; ok {
		return net.JoinHostPort(replacement.String(), strconv.Itoa(int(t.original.Port()))), strings.ToLower(host)
	}
	return t.original.String(), ""
}

func (t *transparentIngress) facts(authority string) *contracts.NativeTransparentTransportFacts {
	destination, override := t.destination(authority)
	t.mu.Lock()
	if t.lastDialDestination != "" {
		destination = t.lastDialDestination
	}
	serverName := t.serverName
	t.mu.Unlock()
	facts := &contracts.NativeTransparentTransportFacts{TunnelID: t.id, Protocol: t.protocol,
		NativeConnectionID:  t.nativeConnectionID,
		OriginalDestination: t.original.String(), DialDestination: destination,
		ServerName: serverName, HttpAuthority: authority, OverrideHost: override}
	if t.c.capture != nil {
		facts.CaptureSourceID = t.c.capture.Owner.CaptureID
	}
	return facts
}

func transparentRequestFacts(r *http.Request) *contracts.NativeTransparentTransportFacts {
	if t, ok := r.Context().Value(transparentRequestKey{}).(*transparentIngress); ok {
		return t.facts(r.Host)
	}
	return nil
}

func transparentRoundTrip(fallback *http.Transport, original, outgoing *http.Request) (*http.Response, error) {
	if t, ok := original.Context().Value(transparentRequestKey{}).(*transparentIngress); ok {
		return t.transport.RoundTrip(outgoing)
	}
	return fallback.RoundTrip(outgoing)
}

func transparentNoRoute(err error) bool {
	return errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH)
}

func transparentIPv6Destination(destination string) (host, port string, ok bool) {
	host, port, err := net.SplitHostPort(destination)
	if err != nil {
		return "", "", false
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() != nil {
		return "", "", false
	}
	return host, port, true
}

// A fallback name must come from this connection's TLS SNI or HTTP authority.
// IP literals and malformed names cannot establish the original host identity.
func (t *transparentIngress) fallbackHost(authority string) string {
	t.mu.Lock()
	name := strings.TrimSpace(t.serverName)
	t.mu.Unlock()
	if name == "" {
		name = (&url.URL{Host: authority}).Hostname()
	}
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	if name == "" || net.ParseIP(name) != nil || !validEnvironmentHost(name) {
		return ""
	}
	return name
}

// dialIPv4AfterNoRoute performs at most one DNS-backed IPv4 retry. It only
// runs after the literal IPv6 connection returned a kernel no-route error.
func (t *transparentIngress) dialIPv4AfterNoRoute(ctx context.Context, network, destination, authority string, initial error) (net.Conn, string, string, string, error) {
	_, port, ok := transparentIPv6Destination(destination)
	if !ok || network != "tcp" && network != "tcp4" {
		return nil, "", "ipv6_no_route_not_eligible", "", initial
	}
	host := t.fallbackHost(authority)
	if host == "" {
		return nil, "", "ipv6_no_route_name_unavailable", "", initial
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, host, "ipv6_no_route_dns_failed", "", initial
	}
	selected := ""
	for _, candidate := range ips {
		if ipv4 := candidate.IP.To4(); ipv4 != nil {
			selected = net.JoinHostPort(ipv4.String(), port)
			break
		}
	}
	if selected == "" {
		return nil, host, "ipv6_no_route_no_ipv4", "", initial
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, selected)
	if err != nil {
		return nil, host, "ipv6_no_route_ipv4_dial_failed", selected, err
	}
	return conn, host, "ipv6_no_route_ipv4_selected", selected, nil
}

func (t *transparentIngress) dialEvidence() (destination, attempted, reason, host, selected string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastDialDestination, t.lastDialAttemptDestination, t.dialFallbackReason, t.dialFallbackHost, t.dialFallbackSelected
}

func (t *transparentIngress) dial(ctx context.Context, network, authority string) (net.Conn, error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, context.Canceled
	}
	t.dials.Add(1)
	t.mu.Unlock()
	defer t.dials.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	destination, override := t.destination(authority)
	conn, err := (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, destination)
	attemptedDestination := destination
	initialErr := err
	fallbackReason, fallbackHost, fallbackSelected := "", "", ""
	if err != nil && transparentNoRoute(err) {
		if override != "" {
			fallbackReason = "ipv6_no_route_explicit_override_preserved"
		} else {
			conn, fallbackHost, fallbackReason, fallbackSelected, err = t.dialIPv4AfterNoRoute(ctx, network, destination, authority, err)
			if fallbackSelected != "" {
				destination = fallbackSelected
			}
		}
	}
	t.mu.Lock()
	t.lastDialDestination = destination
	t.lastDialAttemptDestination = attemptedDestination
	t.dialFallbackReason = fallbackReason
	t.dialFallbackHost = fallbackHost
	t.dialFallbackSelected = fallbackSelected
	t.mu.Unlock()
	var owned *transparentUpstreamConn
	if conn != nil {
		owned = &transparentUpstreamConn{Conn: conn, owner: t}
		t.mu.Lock()
		t.upstream[owned] = true
		t.mu.Unlock()
	}
	data := map[string]any{"tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID, "bindingId": t.c.binding.Info.BindingID,
		"deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision, "originalDestination": t.original.String(),
		"dialDestination": destination, "connected": err == nil}
	data["dialAttemptDestination"] = attemptedDestination
	if fallbackReason != "" {
		data["dialFallbackReason"] = fallbackReason
	}
	if fallbackHost != "" {
		data["dialFallbackHost"] = fallbackHost
	}
	if fallbackSelected != "" {
		data["dialFallbackSelectedAddress"] = fallbackSelected
	}
	if fallbackReason != "" && initialErr != nil {
		data["dialInitialError"] = initialErr.Error()
	}
	t.mu.Lock()
	data["serverName"] = t.serverName
	t.mu.Unlock()
	if authority != "" {
		data["httpAuthority"] = authority
	}
	if t.nativeConnectionID != "" {
		data["nativeConnectionId"] = t.nativeConnectionID
	}
	if err != nil {
		data["error"] = err.Error()
	}
	if eventErr := t.n.DB.Append(context.Background(), t.l.workspaceID, "network.tunnel_dial", t.c.binding.Info.BindingID, data); eventErr != nil {
		t.c.binding.stop()
		if owned != nil {
			_ = owned.Close()
		}
		return nil, eventErr
	}
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = owned.Close()
		return nil, context.Canceled
	}
	t.mu.Unlock()
	return owned, nil
}

func (t *transparentIngress) close() error {
	t.closeOnce.Do(func() {
		defer close(t.closeDone)
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		t.cancel()
		t.dials.Wait()
		t.mu.Lock()
		conns := make([]*transparentUpstreamConn, 0, len(t.upstream))
		for conn := range t.upstream {
			conns = append(conns, conn)
		}
		t.mu.Unlock()
		t.transport.CloseIdleConnections()
		for _, conn := range conns {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				t.closeErr = errors.Join(t.closeErr, err)
			}
		}
	})
	<-t.closeDone
	return t.closeErr
}

type transparentUpstreamConn struct {
	net.Conn
	owner     *transparentIngress
	closeOnce sync.Once
	closeErr  error
}

func (c *transparentUpstreamConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.Conn.Close()
		if c.closeErr == nil || errors.Is(c.closeErr, net.ErrClosed) {
			c.owner.mu.Lock()
			delete(c.owner.upstream, c)
			c.owner.mu.Unlock()
		}
	})
	return c.closeErr
}

type transparentSourceConn struct {
	net.Conn
	owner *transparentIngress
}

func (c *transparentSourceConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.owner.readBytes.Add(int64(n))
	return n, err
}
func (c *transparentSourceConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.owner.writeBytes.Add(int64(n))
	return n, err
}

func (t *transparentIngress) event(kind, lifecycle, code string) error {
	data := map[string]any{"captureSourceId": t.id, "tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID, "bindingId": t.c.binding.Info.BindingID,
		"deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision, "protocol": t.protocol,
		"originalDestination": t.original.String(), "serverName": t.serverName, "lifecycle": lifecycle,
		"clientReadBytes": t.readBytes.Load(), "clientWrittenBytes": t.writeBytes.Load(), "decodedRequests": t.requests.Load(),
		"httpDecoded": t.requests.Load() > 0, "notProofOfAppIdentity": true}
	if t.nativeConnectionID != "" {
		data["nativeConnectionId"] = t.nativeConnectionID
	}
	if kind == "network.tls_completed" {
		data["level"] = "L3"
		data["host"] = t.serverName
		if t.serverName == "" {
			data["host"] = t.original.Addr().String()
		}
	}
	if t.protocol != "http" {
		data["dialDestination"], data["overrideHost"] = t.destination("")
	}
	dialDestination, dialAttempt, fallbackReason, fallbackHost, fallbackSelected := t.dialEvidence()
	if dialDestination != "" {
		data["dialDestination"] = dialDestination
	}
	if dialAttempt != "" {
		data["dialAttemptDestination"] = dialAttempt
	}
	if fallbackReason != "" {
		data["dialFallbackReason"] = fallbackReason
	}
	if fallbackHost != "" {
		data["dialFallbackHost"] = fallbackHost
	}
	if fallbackSelected != "" {
		data["dialFallbackSelectedAddress"] = fallbackSelected
	}
	if code != "" {
		data["error"] = code
	}
	t.mu.Lock()
	handshakeError, handshakeComplete := t.tlsHandshakeError, t.tlsHandshakeComplete
	httpRetirement := t.httpRetirement
	opaqueLayer, opaqueTLS := t.opaqueLayer, t.opaqueTLS
	t.mu.Unlock()
	if opaqueLayer != "" {
		data["streamLayer"] = opaqueLayer
		data["protocolDecoded"] = false
		if opaqueTLS != nil {
			data["tlsApplication"] = opaqueTLS
		}
	}
	if httpRetirement != nil {
		data["httpRetirement"] = httpRetirement.facts()
		data["applicationReadBytes"] = httpRetirement.applicationReadBytes
		data["applicationReadEOF"] = httpRetirement.applicationReadEOF
		data["applicationReadFailed"] = httpRetirement.applicationReadErr != nil
		data["cleanEmptyHttp"] = httpRetirement.cleanEmpty()
	}
	if handshakeError != "" {
		data["tlsHandshakeStage"] = "downstream"
		data["tlsHandshakeError"] = handshakeError
		data["tlsHandshakeComplete"] = handshakeComplete
	}
	if kind == "network.tunnel_closed" || kind == "network.tunnel_retirement_unknown" {
		data["producersRetired"] = kind == "network.tunnel_closed"
	}
	if kind == "network.tunnel_closed" {
		data["captureSourceRetired"] = true
	}
	if err := t.n.DB.Append(context.Background(), t.l.workspaceID, kind, t.c.binding.Info.BindingID, data); err != nil {
		t.c.binding.stop()
		return err
	}
	return nil
}

func (t *transparentIngress) gap(reason string) error {
	t.gapOnce.Do(func() {
		t.gapErr = t.appendGap(reason, nil)
	})
	return t.gapErr
}

func (t *transparentIngress) appendGap(reason string, proof *tlsPreapplicationFailure) error {
	data := map[string]any{"reason": reason, "captureSourceId": t.id, "tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID,
		"bindingId": t.c.binding.Info.BindingID, "deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision,
		"protocol": t.protocol, "originalDestination": t.original.String()}
	if t.nativeConnectionID != "" {
		data["nativeConnectionId"] = t.nativeConnectionID
	}
	t.mu.Lock()
	httpRetirement := t.httpRetirement
	t.mu.Unlock()
	if httpRetirement != nil {
		data["httpRetirement"] = httpRetirement.facts()
	}
	if proof != nil {
		data["tlsPreapplication"] = proof
	}
	var err error
	if proof != nil {
		err = t.n.publishTLSPreapplicationGap(t.l.workspaceID, t.c.binding.Info, data)
	} else {
		err = t.n.DB.Append(context.Background(), t.l.workspaceID, "network.capture_gap", t.c.binding.Info.BindingID, data)
	}
	if err != nil {
		t.c.binding.stop()
		return err
	}
	return nil
}

func (t *transparentIngress) retire(source net.Conn, terminal string, cancelled bool) {
	if cancelled && terminal == "" {
		terminal = "tunnel_cancelled"
	}
	t.mu.Lock()
	retirement := t.httpRetirement
	opaque := t.protocol == "opaque" || t.opaqueLayer != ""
	preapplicationPublished := t.tlsPreapplicationPublished
	t.mu.Unlock()
	cleanEmpty := retirement != nil && retirement.cleanEmpty()
	if cancelled && !opaque {
		_ = t.gap("transparent_tunnel_cancelled")
	}
	if !opaque && (terminal != "" || t.requests.Load() == 0 && !cleanEmpty) {
		if terminal != "transparent_tls_handshake_failed" || !preapplicationPublished || cancelled {
			_ = t.gap("transparent_http_capture_incomplete")
		}
	}
	var cleanupErr error
	if err := source.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		cleanupErr = errors.Join(errors.New("TRANSPARENT_SOURCE_CLOSE_UNCONFIRMED"), err)
	}
	if err := t.close(); err != nil {
		cleanupErr = errors.Join(cleanupErr, errors.New("TRANSPARENT_UPSTREAM_CLOSE_UNCONFIRMED"), err)
	}
	if cleanupErr != nil {
		t.c.binding.recordCleanupFailure(cleanupErr)
		_ = t.gap("transparent_tunnel_cleanup_unconfirmed")
		_ = t.event("network.tunnel_retirement_unknown", "unknown", cleanupErr.Error())
		return
	}
	if err := t.event("network.tunnel_closed", "closed", terminal); err != nil {
		t.c.binding.recordCleanupFailure(err)
	}
}

func (n *Netplane) connectTransparent(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	protocol, target, err := transparentTarget(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	identities := r.Header.Values(transparentConnectionHeader)
	if len(identities) != 1 || len(identities[0]) != 32 || strings.Trim(identities[0], "0123456789abcdef") != "" {
		http.Error(w, "TRANSPARENT_CONNECTION_ID_INVALID", http.StatusBadRequest)
		return
	}
	if !c.binding.enter() {
		http.Error(w, "binding sealed", http.StatusServiceUnavailable)
		return
	}
	defer c.binding.Active.Add(-1)
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	t := newTransparentIngress(n, l, c, protocol, target)
	t.nativeConnectionID = identities[0]
	defer t.close()
	stop := context.AfterFunc(t.ctx, func() {
		if protocol != "opaque" {
			_ = t.gap("transparent_tunnel_cancelled")
		}
		_ = raw.Close()
		t.close()
	})
	defer stop()
	terminal := "tunnel_not_established"
	defer func() {
		cancelled := t.ctx.Err() != nil
		stop()
		t.retire(raw, terminal, cancelled)
	}()
	if err := t.event("network.tunnel_opened", "open", ""); err != nil {
		return
	}
	if protocol == "opaque" {
		if err := t.gap("transparent_opaque_undecoded"); err != nil {
			return
		}
	}
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n" + transparentProtocolHeader + ": " + protocol + "\r\n" + transparentConnectionHeader + ": " + t.nativeConnectionID + "\r\n\r\n"); err != nil {
		return
	}
	if err = rw.Flush(); err != nil {
		return
	}
	source := &transparentSourceConn{Conn: &bufferedConn{Conn: raw, reader: rw.Reader}, owner: t}
	if protocol == "opaque" {
		terminal = t.relayOpaque(source, transportLayerTCP, nil)
		return
	}
	terminal = t.serveHTTP(source)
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
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		if t.protocol == "http" && !useH2 && (in.ProtoMajor != 1 || httpguts.HeaderValuesContainsToken(in.Header.Values("Upgrade"), "h2c")) {
			_ = t.gap("transparent_h2c_unsupported")
			out.Header().Set("Connection", "close")
			out.Header().Set("X-Vilox-Error", "TRANSPARENT_H2C_UNSUPPORTED")
			http.Error(out, "TRANSPARENT_H2C_UNSUPPORTED", http.StatusHTTPVersionNotSupported)
			return
		}
		in.URL.Scheme = "http"
		if t.protocol == "tls" {
			in.URL.Scheme = "https"
		}
		in.URL.Host = in.Host
		in.Header.Del("Proxy-Authorization")
		in = in.WithContext(context.WithValue(in.Context(), transparentRequestKey{}, t))
		t.requests.Add(1)
		t.n.forward(t.l, t.c, out, in)
	})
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

func closeTransparentWrite(conn net.Conn) {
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
		case *transparentUpstreamConn:
			conn = typed.Conn
		default:
			if half, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = half.CloseWrite()
			}
			return
		}
	}
}

func (t *transparentIngress) pumpOpaque(source net.Conn) (terminal string) {
	if !t.c.enterRequest() {
		return "transparent_tunnel_draining"
	}
	defer t.c.leaveRequest()
	capture := newOpaqueCapture(t)
	outbound := opaqueDirectionFacts{Direction: "device_to_upstream"}
	inbound := opaqueDirectionFacts{Direction: "upstream_to_device"}
	defer func() { capture.retire(outbound, inbound, terminal) }()
	outboundReader := capture.reader(outbound.Direction, source)
	upstream, err := t.opaqueUpstream()
	if err != nil {
		// Protocol inspection already observed this prefix. Retain those real
		// bytes even if no upstream connection can accept them; no additional
		// source read or successful relay is implied.
		if replay, ok := source.(*protocolReplayConn); ok {
			if replay.offset < replay.prefix.Len() {
				observed := replay.prefix.Bytes()[replay.offset:]
				outboundReader.facts.ReadBytes += int64(len(observed))
				outboundReader.captureBytes(observed)
			}
		}
		outbound = outboundReader.finish(0, nil)
		return "transparent_upstream_unavailable"
	}
	type relayResult struct {
		facts opaqueDirectionFacts
		err   error
	}
	done := make(chan relayResult, 2)
	relay := func(destination net.Conn, reader *opaqueCaptureReader) {
		written, err := io.Copy(destination, reader)
		closeTransparentWrite(destination)
		done <- relayResult{reader.finish(written, err), err}
	}
	go relay(upstream, outboundReader)
	go relay(source, capture.reader(inbound.Direction, upstream))
	accept := func(result relayResult) {
		if result.facts.Direction == outbound.Direction {
			outbound = result.facts
		} else {
			inbound = result.facts
		}
	}
	code := ""
	for count := 0; count < 2; count++ {
		select {
		case result := <-done:
			accept(result)
			if result.err != nil {
				code = "transparent_opaque_copy_failed"
				_ = source.Close()
				t.close()
			}
		case <-t.ctx.Done():
			_ = source.Close()
			t.close()
			for ; count < 2; count++ {
				accept(<-done)
			}
			return "transparent_tunnel_cancelled"
		}
	}
	return code
}
