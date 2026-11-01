package netplane

import (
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
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

const transparentProtocolHeader = "Vilox-Tunnel-Protocol"

type transparentRequestKey struct{}

// A transparent ingress stays inside the accepted listener/binding producer.
// Its private transport cannot pool one original destination with another.
type transparentIngress struct {
	n          *Netplane
	l          *listener
	c          *boundConn
	id         string
	protocol   string
	original   netip.AddrPort
	serverName string
	transport  *http.Transport
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	upstream   map[*transparentUpstreamConn]bool
	closeOnce  sync.Once
	closeDone  chan struct{}
	closeErr   error
	gapOnce    sync.Once
	gapErr     error
	dials      sync.WaitGroup
	requests   atomic.Int64
	readBytes  atomic.Int64
	writeBytes atomic.Int64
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
	return &contracts.NativeTransparentTransportFacts{TunnelID: t.id, Protocol: t.protocol,
		OriginalDestination: t.original.String(), DialDestination: destination,
		ServerName: t.serverName, HttpAuthority: authority, OverrideHost: override}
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
	destination, _ := t.destination(authority)
	conn, err := (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, destination)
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
	if code != "" {
		data["error"] = code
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
		t.gapErr = t.n.DB.Append(context.Background(), t.l.workspaceID, "network.capture_gap", t.c.binding.Info.BindingID,
			map[string]any{"reason": reason, "captureSourceId": t.id, "tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID,
				"bindingId": t.c.binding.Info.BindingID, "deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision,
				"protocol": t.protocol, "originalDestination": t.original.String()})
		if t.gapErr != nil {
			t.c.binding.stop()
		}
	})
	return t.gapErr
}

func (t *transparentIngress) retire(source net.Conn, terminal string, cancelled bool) {
	if cancelled && terminal == "" {
		terminal = "tunnel_cancelled"
	}
	if t.protocol != "opaque" && (terminal != "" || t.requests.Load() == 0) {
		_ = t.gap("transparent_http_capture_incomplete")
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
	_ = t.event("network.tunnel_closed", "closed", terminal)
}

func (n *Netplane) connectTransparent(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	protocol, target, err := transparentTarget(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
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
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n" + transparentProtocolHeader + ": " + protocol + "\r\n\r\n"); err != nil {
		return
	}
	if err = rw.Flush(); err != nil {
		return
	}
	source := &transparentSourceConn{Conn: &bufferedConn{Conn: raw, reader: rw.Reader}, owner: t}
	if protocol == "opaque" {
		terminal = t.pumpOpaque(source)
		return
	}
	conn := net.Conn(source)
	useH2 := false
	if protocol == "tls" {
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
				name = target.Addr().String()
			} else if !validEnvironmentHost(name) {
				t.mu.Unlock()
				return nil, errors.New("TRANSPARENT_SERVER_NAME_INVALID")
			}
			t.transport.TLSClientConfig.ServerName = name
			t.mu.Unlock()
			return l.CA.Leaf(name)
		}}
		tlsConn := tls.Server(source, config)
		if err := tlsConn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if err := tlsConn.HandshakeContext(t.ctx); err != nil {
			terminal = "transparent_tls_handshake_failed"
			return
		}
		if err := tlsConn.SetDeadline(time.Time{}); err != nil {
			return
		}
		if err := t.event("network.tls_completed", "open", ""); err != nil {
			return
		}
		conn, useH2 = tlsConn, tlsConn.ConnectionState().NegotiatedProtocol == "h2"
	}
	terminal = ""
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		if protocol == "http" && (in.ProtoMajor != 1 || strings.EqualFold(in.Header.Get("Upgrade"), "h2c")) {
			_ = t.gap("transparent_h2c_unsupported")
			out.Header().Set("Connection", "close")
			out.Header().Set("X-Vilox-Error", "TRANSPARENT_H2C_UNSUPPORTED")
			http.Error(out, "TRANSPARENT_H2C_UNSUPPORTED", http.StatusHTTPVersionNotSupported)
			return
		}
		in.URL.Scheme = "http"
		if protocol == "tls" {
			in.URL.Scheme = "https"
		}
		in.URL.Host = in.Host
		in.Header.Del("Proxy-Authorization")
		in = in.WithContext(context.WithValue(in.Context(), transparentRequestKey{}, t))
		t.requests.Add(1)
		n.forward(l, c, out, in)
	})
	retirement := n.serveTunnelHTTP(c, t.ctx, conn, handler, useH2)
	if retirement.drainErr != nil {
		terminal = "transparent_http_drain_failed"
	}
	if retirement.actualCloseErr != nil {
		c.binding.recordCleanupFailure(errors.Join(errors.New("TRANSPARENT_SOURCE_CLOSE_UNCONFIRMED"), retirement.actualCloseErr))
	}
}

func closeTransparentWrite(conn net.Conn) {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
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

func (t *transparentIngress) pumpOpaque(source net.Conn) string {
	if !t.c.enterRequest() {
		return "transparent_tunnel_draining"
	}
	defer t.c.leaveRequest()
	upstream, err := t.dial(t.ctx, "tcp", t.original.String())
	if err != nil {
		return "transparent_upstream_unavailable"
	}
	done := make(chan error, 2)
	go func() { _, err := io.Copy(upstream, source); closeTransparentWrite(upstream); done <- err }()
	go func() { _, err := io.Copy(source, upstream); closeTransparentWrite(source); done <- err }()
	code := ""
	for count := 0; count < 2; count++ {
		select {
		case err := <-done:
			if err != nil {
				code = "transparent_opaque_copy_failed"
				_ = source.Close()
				t.close()
			}
		case <-t.ctx.Done():
			_ = source.Close()
			t.close()
			for ; count < 2; count++ {
				<-done
			}
			return "transparent_tunnel_cancelled"
		}
	}
	return code
}
