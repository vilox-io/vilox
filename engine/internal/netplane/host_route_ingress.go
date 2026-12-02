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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type hostRouteRequestKey struct{}

// A host-route ingress stays inside the accepted listener/binding producer.
// Its private transport cannot pool one original destination with another.
type hostRouteIngress struct {
	n                   *Netplane
	l                   *listener
	c                   *boundConn
	id                  string
	nativeConnectionID  string
	protocol            string
	original            netip.AddrPort
	applicationEndpoint string
	serverName          string
	upstreamAddress     string
	transport           *http.Transport
	http2Transport      bool
	ctx                 context.Context
	cancel              context.CancelFunc
	mu                  sync.Mutex
	closed              bool
	upstream            map[*hostRouteUpstreamConn]bool
	closeOnce           sync.Once
	closeDone           chan struct{}
	closeErr            error
	gapOnce             sync.Once
	gapErr              error
	dials               sync.WaitGroup
	requests            atomic.Int64
	readBytes           atomic.Int64
	writeBytes          atomic.Int64

	tlsHandshakeError    string
	tlsHandshakeComplete bool
	tlsRecordBoundaries  bool
	opaqueLayer          string
	opaqueTLS            *opaqueTLSLayer
	lastDialDestination  string
}

func newHostRouteIngress(n *Netplane, l *listener, c *boundConn, protocol string, target netip.AddrPort) *hostRouteIngress {
	ctx, cancel := context.WithCancel(c.sourceContext)
	t := &hostRouteIngress{n: n, l: l, c: c, id: store.ID("tunnel"), protocol: protocol, original: target,
		ctx: ctx, cancel: cancel, upstream: map[*hostRouteUpstreamConn]bool{}, closeDone: make(chan struct{})}
	t.transport = c.binding.Transport.Clone()
	t.transport.Proxy = nil
	t.transport.DialContext = t.dial
	t.transport.DialTLSContext = nil
	if t.transport.TLSClientConfig == nil {
		t.transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return t
}

func (t *hostRouteIngress) destination(authority string) (string, string) {
	if t.upstreamAddress != "" {
		return t.upstreamAddress, ""
	}
	host := (&url.URL{Host: authority}).Hostname()
	if t.protocol == "tls" && t.serverName != "" {
		host = t.serverName
	}
	if replacement, ok := t.c.binding.environment.hosts[strings.ToLower(host)]; ok {
		return net.JoinHostPort(replacement.String(), t.endpointPort()), strings.ToLower(host)
	}
	return t.endpoint(), ""
}

func (t *hostRouteIngress) facts(authority string) *contracts.NativeStreamTransportFacts {
	_, override := t.destination(authority)
	t.mu.Lock()
	destination := t.lastDialDestination
	serverName := t.serverName
	t.mu.Unlock()
	return &contracts.NativeStreamTransportFacts{TunnelID: t.id, Protocol: t.protocol,
		OriginalDestination: t.originalDestination(), ApplicationEndpoint: t.applicationEndpoint, DialDestination: destination,
		ServerName: serverName, HttpAuthority: authority, OverrideHost: override}
}

func hostRouteRequestFacts(r *http.Request) *contracts.NativeStreamTransportFacts {
	if t, ok := r.Context().Value(hostRouteRequestKey{}).(*hostRouteIngress); ok {
		facts := t.facts(r.Host)
		// Each request's trace establishes its assigned socket (including H2
		// reuse). A mock must not inherit a previous request's upstream peer.
		facts.DialDestination = ""
		return facts
	}
	return nil
}

func hostRouteRoundTrip(fallback *http.Transport, original, outgoing *http.Request) (*http.Response, error) {
	if p, ok := original.Context().Value(proxyHTTP2IngressKey{}).(*proxyHTTP2Ingress); ok {
		return p.transport.RoundTrip(outgoing)
	}
	if t, ok := original.Context().Value(hostRouteRequestKey{}).(*hostRouteIngress); ok {
		return t.roundTripHTTP(original, outgoing)
	}
	return fallback.RoundTrip(outgoing)
}

func (t *hostRouteIngress) dial(ctx context.Context, network, authority string) (result net.Conn, resultErr error) {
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
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var conn net.Conn
	var err error
	if t.upstreamAddress != "" {
		conn, err = dialer.DialContext(ctx, network, destination)
	} else {
		if _, present := ctx.Value(upstreamRouteOwnerKey{}).(upstreamRouteScope); !present {
			ctx, err = t.n.upstreamRouteContext(ctx, t.c, t.c.binding, "")
		}
		if err == nil {
			conn, _, err = t.n.dialUpstream(ctx, dialer, network, destination)
		}
	}
	t.mu.Lock()
	t.lastDialDestination = ""
	if err == nil && conn != nil {
		t.lastDialDestination = conn.RemoteAddr().String()
	}
	t.mu.Unlock()
	var owned *hostRouteUpstreamConn
	if conn != nil {
		owned = &hostRouteUpstreamConn{Conn: conn, owner: t}
		t.mu.Lock()
		t.upstream[owned] = true
		t.mu.Unlock()
	}
	data := map[string]any{"tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID, "bindingId": t.c.binding.Info.BindingID,
		"deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision, "connected": err == nil}
	t.addEndpointFacts(data)
	if err == nil && conn != nil {
		data["dialDestination"] = conn.RemoteAddr().String()
	}
	t.mu.Lock()
	data["serverName"] = t.serverName
	t.mu.Unlock()
	if authority != "" {
		data["httpAuthority"] = authority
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

func (t *hostRouteIngress) close() error {
	t.closeOnce.Do(func() {
		defer close(t.closeDone)
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		t.cancel()
		t.dials.Wait()
		t.mu.Lock()
		conns := make([]*hostRouteUpstreamConn, 0, len(t.upstream))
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

type hostRouteUpstreamConn struct {
	net.Conn
	owner     *hostRouteIngress
	closeOnce sync.Once
	closeErr  error
}

func (c *hostRouteUpstreamConn) Close() error {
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

type hostRouteSourceConn struct {
	net.Conn
	owner *hostRouteIngress
}

func (c *hostRouteSourceConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.owner.readBytes.Add(int64(n))
	return n, err
}

func (c *hostRouteSourceConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.owner.writeBytes.Add(int64(n))
	return n, err
}

func (t *hostRouteIngress) event(kind, lifecycle, code string) error {
	data := map[string]any{"captureSourceId": t.id, "tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID, "bindingId": t.c.binding.Info.BindingID,
		"deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision, "protocol": t.protocol,
		"serverName": t.serverName, "lifecycle": lifecycle,
		"clientReadBytes": t.readBytes.Load(), "clientWrittenBytes": t.writeBytes.Load(), "decodedRequests": t.requests.Load(),
		"httpDecoded": t.requests.Load() > 0, "notProofOfAppIdentity": true}
	t.addEndpointFacts(data)
	if kind == "network.tls_completed" {
		data["level"] = "L3"
		data["host"] = t.serverName
		if t.serverName == "" {
			data["host"] = t.endpointHost()
		}
	}
	if _, override := t.destination(""); override != "" {
		data["overrideHost"] = override
	}
	t.mu.Lock()
	dialDestination := t.lastDialDestination
	handshakeError, handshakeComplete := t.tlsHandshakeError, t.tlsHandshakeComplete
	opaqueLayer, opaqueTLS := t.opaqueLayer, t.opaqueTLS
	t.mu.Unlock()
	if dialDestination != "" {
		data["dialDestination"] = dialDestination
	}
	if code != "" {
		data["error"] = code
	}
	if opaqueLayer != "" {
		data["streamLayer"] = opaqueLayer
		data["protocolDecoded"] = false
		if opaqueTLS != nil {
			data["tlsApplication"] = opaqueTLS
		}
	}
	if handshakeError != "" {
		data["tlsHandshakeStage"] = "downstream"
		data["tlsHandshakeError"] = handshakeError
		data["tlsHandshakeComplete"] = handshakeComplete
	}
	if err := t.n.DB.Append(context.Background(), t.l.workspaceID, kind, t.c.binding.Info.BindingID, data); err != nil {
		t.c.binding.stop()
		return err
	}
	return nil
}

func (t *hostRouteIngress) gap(reason string) error {
	t.gapOnce.Do(func() {
		t.gapErr = t.appendGap(reason)
	})
	return t.gapErr
}

func (t *hostRouteIngress) appendGap(reason string) error {
	data := map[string]any{"reason": reason, "captureSourceId": t.id, "tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID,
		"bindingId": t.c.binding.Info.BindingID, "deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision,
		"protocol": t.protocol}
	t.addEndpointFacts(data)
	err := t.n.DB.Append(context.Background(), t.l.workspaceID, "network.capture_gap", t.c.binding.Info.BindingID, data)
	if err != nil {
		t.c.binding.stop()
		return err
	}
	return nil
}

func (t *hostRouteIngress) retire(source net.Conn, terminal string, cancelled bool) {
	if cancelled && terminal == "" {
		terminal = "host_route_tunnel_cancelled"
	}
	opaque := t.protocol == "opaque" || t.opaqueLayer != ""
	if cancelled && !opaque {
		_ = t.gap("host_route_tunnel_cancelled")
	}
	if !opaque && terminal != "" && terminal != "host_route_tls_handshake_failed" {
		_ = t.gap("host_route_http_capture_incomplete")
	}
	var cleanupErr error
	sourceErr := source.Close()
	if sourceErr != nil && !errors.Is(sourceErr, net.ErrClosed) {
		cleanupErr = errors.Join(errors.New("HOST_ROUTE_SOURCE_CLOSE_UNCONFIRMED"), sourceErr)
	}
	upstreamErr := t.close()
	if err := upstreamErr; err != nil {
		cleanupErr = errors.Join(cleanupErr, errors.New("HOST_ROUTE_UPSTREAM_CLOSE_UNCONFIRMED"), err)
	}
	if cleanupErr != nil {
		t.c.recordSourceFailure(cleanupErr)
		_ = t.gap("host_route_tunnel_cleanup_unconfirmed")
		_ = t.event("network.tunnel_closed", "failed", cleanupErr.Error())
	} else if err := t.event("network.tunnel_closed", "closed", terminal); err != nil {
		t.c.recordSourceFailure(err)
	}
}

func closeHostRouteWrite(conn net.Conn) {
	for {
		switch typed := conn.(type) {
		case *boundConn:
			conn = typed.Conn
		case *bufferedConn:
			conn = typed.Conn
		case *protocolReplayConn:
			conn = typed.Conn
		case *hostRouteSourceConn:
			conn = typed.Conn
		case *hostRouteUpstreamConn:
			conn = typed.Conn
		default:
			if half, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = half.CloseWrite()
			}
			return
		}
	}
}

func (t *hostRouteIngress) pumpOpaque(source net.Conn) (terminal string) {
	if !t.c.enterRequest() {
		return "host_route_tunnel_draining"
	}
	defer t.c.leaveRequest()
	capture := newOpaqueCapture(t)
	outbound := opaqueDirectionFacts{Direction: "device_to_upstream"}
	inbound := opaqueDirectionFacts{Direction: "upstream_to_device"}
	defer func() { capture.retire(outbound, inbound, terminal) }()
	outboundReader := capture.reader(outbound.Direction, source)
	upstream, err := t.opaqueUpstream()
	if err != nil {
		outbound = outboundReader.finish(0, nil)
		return "host_route_upstream_unavailable"
	}
	type relayResult struct {
		facts opaqueDirectionFacts
		err   error
	}
	done := make(chan relayResult, 2)
	relay := func(destination net.Conn, reader *opaqueCaptureReader) {
		written, err := io.Copy(destination, reader)
		closeHostRouteWrite(destination)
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
				code = "host_route_opaque_copy_failed"
				_ = source.Close()
				t.close()
			}
		case <-t.ctx.Done():
			_ = source.Close()
			t.close()
			for ; count < 2; count++ {
				accept(<-done)
			}
			return "host_route_tunnel_cancelled"
		}
	}
	return code
}

func (t *hostRouteIngress) originalDestination() string {
	if t.original.IsValid() {
		return t.original.String()
	}
	return ""
}

func (t *hostRouteIngress) endpoint() string {
	if t.upstreamAddress != "" {
		return t.upstreamAddress
	}
	return t.original.String()
}

func (t *hostRouteIngress) endpointHost() string {
	host, _, _ := net.SplitHostPort(t.endpoint())
	return host
}

func (t *hostRouteIngress) endpointPort() string {
	_, port, _ := net.SplitHostPort(t.endpoint())
	return port
}

func (t *hostRouteIngress) addEndpointFacts(data map[string]any) {
	if t.applicationEndpoint != "" {
		data["applicationEndpoint"] = t.applicationEndpoint
	} else {
		data["originalDestination"] = t.original.String()
	}
	if t.upstreamAddress != "" {
		data["upstreamAddress"] = t.upstreamAddress
	}
}
