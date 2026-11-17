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
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

const transparentProtocolHeader = "Vilox-Tunnel-Protocol"
const transparentConnectionHeader = "Vilox-Tunnel-Connection-Id"
const transparentInitialPrefixHeader = "Vilox-Tunnel-Initial-Prefix-Length"

type transparentRequestKey struct{}

// A transparent ingress stays inside the accepted listener/binding producer.
// Its private transport cannot pool one original destination with another.
type transparentIngress struct {
	n                      *Netplane
	l                      *listener
	c                      *boundConn
	id                     string
	parentTunnelID         string
	nativeConnectionID     string
	protocol               string
	original               netip.AddrPort
	applicationEndpoint    string
	serverName             string
	upstreamAddress        string
	transport              *http.Transport
	http2Transport         bool
	connectChannel         *transparentConnectChannel
	ctx                    context.Context
	cancel                 context.CancelFunc
	mu                     sync.Mutex
	closed                 bool
	upstream               map[*transparentUpstreamConn]bool
	closeOnce              sync.Once
	closeDone              chan struct{}
	closeErr               error
	gapOnce                sync.Once
	gapErr                 error
	dials                  sync.WaitGroup
	dialLifecycle          transparentDialLifecycle
	opaquePump             *opaquePumpLifecycle
	opaqueArchive          *opaqueRetirementArchive
	sourceCloseCompleted   bool
	upstreamCloseCompleted bool
	requests               atomic.Int64
	readBytes              atomic.Int64
	writeBytes             atomic.Int64
	wire                   *vpntunnel.TCPStreamObserver
	wireReadErrors         []error
	wireChanged            chan struct{}
	wireVersion            uint64
	retirementStarted      bool
	retirementDone         chan struct{}
	gateway                *gatewayTCP

	tlsHandshakeError          string
	tlsHandshakeComplete       bool
	tlsRecordBoundaries        bool
	tlsPreapplicationPublished bool
	httpRetirement             *tunnelHTTPRetirement
	liveTLS                    *tlsInputCheckpoint
	liveHTTP                   *retiringTunnelHTTPConn
	opaqueLayer                string
	opaqueTLS                  *opaqueTLSLayer
	lastDialDestination        string
	lastDialAttemptDestination string
	dialFallbackReason         string
	dialFallbackHost           string
	dialFallbackSelected       string
}

func (t *transparentIngress) setLiveTLSOwner(owner *tlsInputCheckpoint) {
	t.mu.Lock()
	t.liveTLS = owner
	t.mu.Unlock()
}

func (t *transparentIngress) setLiveHTTPOwner(owner *retiringTunnelHTTPConn) {
	t.mu.Lock()
	t.liveHTTP = owner
	t.mu.Unlock()
}

// Copy pointers under the ingress lock; callers must release it before taking
// a TLS/parser/ticket lock or waiting for an admission result.
func (t *transparentIngress) liveInputOwners() (*tlsInputCheckpoint, *retiringTunnelHTTPConn, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.liveTLS, t.liveHTTP, t.closed
}

func transparentTarget(r *http.Request) (string, netip.AddrPort, error) {
	values := r.Header.Values(transparentProtocolHeader)
	if len(values) != 1 || values[0] != "http" && values[0] != "tls" && values[0] != "opaque" && values[0] != "unclassified" {
		return "", netip.AddrPort{}, errors.New("TRANSPARENT_PROTOCOL_INVALID")
	}
	target, err := netip.ParseAddrPort(r.URL.Host)
	if err != nil || target.Port() == 0 || target.Addr().Zone() != "" {
		return "", netip.AddrPort{}, errors.New("TRANSPARENT_ORIGINAL_DESTINATION_REQUIRED")
	}
	return values[0], target, nil
}

func newTransparentIngress(n *Netplane, l *listener, c *boundConn, protocol string, target netip.AddrPort) *transparentIngress {
	ctx, cancel := context.WithCancel(c.sourceContext)
	t := &transparentIngress{n: n, l: l, c: c, id: store.ID("tunnel"), protocol: protocol, original: target,
		ctx: ctx, cancel: cancel, upstream: map[*transparentUpstreamConn]bool{}, closeDone: make(chan struct{}), retirementDone: make(chan struct{})}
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
	if t.connectChannel != nil {
		return t.connectChannel.destination, ""
	}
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

// A scoped capture re-originates TLS from the Mac. When the device owns a ready
// direct host route for this exact stream endpoint, that route's declared
// upstream CA is the Mac-side trust, the same material host-route capture uses.
func (n *Netplane) upstreamRouteTLS(c *boundConn, endpoint string) (*tls.Config, error) {
	if n.HostRoutes == nil || c.sourceGrant.CaptureScope == "" {
		return nil, nil
	}
	routes, err := n.HostRoutes.List(c.sourceContext, c.sourceGrant.WorkspaceID)
	if err != nil {
		return nil, err
	}
	for _, route := range routes {
		if route.State == "ready" && route.Kind == "direct" && route.DeviceID == c.sourceGrant.DeviceID &&
			route.DeviceAddress == endpoint && route.UpstreamTls.CaDer != "" {
			return devicehostroute.UpstreamTLSConfig(route.HostOrigin, &route.UpstreamTls)
		}
	}
	return nil, nil
}

func (t *transparentIngress) facts(authority string) *contracts.NativeStreamTransportFacts {
	_, override := t.destination(authority)
	t.mu.Lock()
	destination, attempted := t.lastDialDestination, t.lastDialAttemptDestination
	serverName := t.serverName
	t.mu.Unlock()
	facts := &contracts.NativeStreamTransportFacts{TunnelID: t.id, Protocol: t.protocol,
		NativeConnectionID:  t.nativeConnectionID,
		OriginalDestination: t.originalDestination(), ApplicationEndpoint: t.applicationEndpoint, DialDestination: destination, DialAttemptDestination: attempted,
		ServerName: serverName, HttpAuthority: authority, OverrideHost: override}
	if t.c.capture != nil {
		facts.CaptureSourceID = t.c.capture.Owner.CaptureID
	}
	return facts
}

func transparentRequestFacts(r *http.Request) *contracts.NativeStreamTransportFacts {
	if t, ok := r.Context().Value(transparentRequestKey{}).(*transparentIngress); ok {
		facts := t.facts(r.Host)
		// Each request's trace establishes its assigned socket (including H2
		// reuse). A mock must not inherit a previous request's upstream peer.
		facts.DialDestination, facts.DialAttemptDestination = "", ""
		return facts
	}
	return nil
}

func transparentRoundTrip(fallback *http.Transport, original, outgoing *http.Request) (*http.Response, error) {
	if request, ok := original.Context().Value(httpConnectSourceKey{}).(httpConnectRequest); ok && request.source.transport != nil {
		return request.source.transport.RoundTrip(outgoing)
	}
	if p, ok := original.Context().Value(proxyHTTP2IngressKey{}).(*proxyHTTP2Ingress); ok {
		return p.transport.RoundTrip(outgoing)
	}
	if t, ok := original.Context().Value(transparentRequestKey{}).(*transparentIngress); ok {
		return t.roundTripHTTP(original, outgoing)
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

func (t *transparentIngress) dial(ctx context.Context, network, authority string) (result net.Conn, resultErr error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, context.Canceled
	}
	t.dials.Add(1)
	task := t.beginDialTask(network)
	t.mu.Unlock()
	defer t.dials.Done()
	defer func() { t.endDialTask(task, result, resultErr) }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	destination, override := t.destination(authority)
	var conn net.Conn
	var err error
	routeSelected := false
	if t.gateway != nil {
		conn, err = t.gateway.take(ctx, network, destination)
	}
	if conn != nil || err != nil {
		// The original early socket/result belongs to this application dial.
	} else if t.connectChannel != nil {
		conn, err = t.connectChannel.take()
	} else {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		if t.upstreamAddress != "" {
			// This stream already belongs to an explicit host-route selection.
			conn, err = dialer.DialContext(ctx, network, destination)
		} else {
			if _, present := ctx.Value(upstreamRouteOwnerKey{}).(upstreamRouteScope); !present {
				ctx, err = t.n.upstreamRouteContext(ctx, t.c, t.c.binding, "")
			}
			if err == nil {
				conn, routeSelected, err = t.n.dialUpstream(ctx, dialer, network, destination)
				task.DirectReturned = !routeSelected && t.gateway == nil && t.connectChannel == nil && t.upstreamAddress == "" && t.parentTunnelID == ""
			}
		}
	}
	task.Destination = destination
	task.ConnectRefused = task.DirectReturned && typedConnectRefused(err)
	task.ContextLiveAtResult = ctx.Err() == nil
	task.ConnectionReturned = conn != nil
	if conn != nil {
		t.mu.Lock()
		t.dialLifecycle.ConnectionsReturned++
		t.mu.Unlock()
	}
	attemptedDestination := destination
	initialErr := err
	fallbackReason, fallbackHost, fallbackSelected := "", "", ""
	if err != nil && !routeSelected && t.applicationEndpoint == "" && transparentNoRoute(err) && (t.c.capture == nil || !t.c.capture.GatewayTCP) {
		task.FallbackStarted = true
		if override != "" {
			fallbackReason = "ipv6_no_route_explicit_override_preserved"
		} else {
			conn, fallbackHost, fallbackReason, fallbackSelected, err = t.dialIPv4AfterNoRoute(ctx, network, destination, authority, err)
			if conn != nil {
				task.ConnectionReturned = true
				t.mu.Lock()
				t.dialLifecycle.ConnectionsReturned++
				t.mu.Unlock()
			}
			if fallbackSelected != "" {
				destination = fallbackSelected
			}
		}
	}
	t.mu.Lock()
	t.lastDialDestination = ""
	if err == nil && conn != nil {
		t.lastDialDestination = conn.RemoteAddr().String()
	}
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
		t.dialLifecycle.ConnectionsRegistered++
		t.mu.Unlock()
	}
	data := map[string]any{"tunnelId": t.id, "sessionId": t.c.binding.Info.SessionID, "bindingId": t.c.binding.Info.BindingID,
		"deviceId": t.l.deviceID, "generation": t.c.binding.Info.Revision, "connected": err == nil}
	t.addEndpointFacts(data)
	if err == nil && conn != nil {
		data["dialDestination"] = conn.RemoteAddr().String()
	}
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
	if t.parentTunnelID != "" {
		data["parentTunnelId"], data["protocolLayer"] = t.parentTunnelID, connectProtocolLayer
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
	task.ResultPublished = true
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
		t.signalWireChanged()
		t.cancel()
		t.mu.Lock()
		gateway := t.gateway
		t.mu.Unlock()
		if gateway != nil {
			t.closeErr = errors.Join(t.closeErr, gateway.retire())
		}
		t.dials.Wait()
		t.mu.Lock()
		t.dialLifecycle.TasksJoined = true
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
	if c.owner.wire != nil {
		c.owner.mu.Lock()
		c.owner.wire.Observe(b[:n], err)
		if err != nil && err != io.EOF {
			c.owner.wireReadErrors = append(c.owner.wireReadErrors, err)
		}
		c.owner.wireVersion++
		if c.owner.wireChanged != nil {
			close(c.owner.wireChanged)
			c.owner.wireChanged = nil
		}
		c.owner.mu.Unlock()
	}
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
		"serverName": t.serverName, "lifecycle": lifecycle,
		"clientReadBytes": t.readBytes.Load(), "clientWrittenBytes": t.writeBytes.Load(), "decodedRequests": t.requests.Load(),
		"httpDecoded": t.requests.Load() > 0, "notProofOfAppIdentity": true}
	t.addEndpointFacts(data)
	if t.nativeConnectionID != "" {
		data["nativeConnectionId"] = t.nativeConnectionID
	}
	if t.parentTunnelID != "" {
		data["parentTunnelId"], data["protocolLayer"] = t.parentTunnelID, connectProtocolLayer
	}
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
		"protocol": t.protocol}
	t.addEndpointFacts(data)
	if t.nativeConnectionID != "" {
		data["nativeConnectionId"] = t.nativeConnectionID
	}
	if t.parentTunnelID != "" {
		data["parentTunnelId"], data["protocolLayer"] = t.parentTunnelID, connectProtocolLayer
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
	defer close(t.retirementDone)
	defer t.c.unregisterLiveInputOwner(t)
	if cancelled && terminal == "" {
		terminal = "tunnel_cancelled"
	}
	t.mu.Lock()
	t.retirementStarted = true
	retirement := t.httpRetirement
	opaque := t.protocol == "opaque" || t.opaqueLayer != ""
	preapplicationPublished := t.tlsPreapplicationPublished
	t.mu.Unlock()
	t.signalWireChanged()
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
	sourceErr := source.Close()
	t.mu.Lock()
	t.sourceCloseCompleted = sourceErr == nil || errors.Is(sourceErr, net.ErrClosed)
	t.mu.Unlock()
	if sourceErr != nil && !errors.Is(sourceErr, net.ErrClosed) {
		cleanupErr = errors.Join(errors.New("TRANSPARENT_SOURCE_CLOSE_UNCONFIRMED"), sourceErr)
	}
	upstreamErr := t.close()
	t.mu.Lock()
	t.upstreamCloseCompleted = upstreamErr == nil
	t.mu.Unlock()
	if err := upstreamErr; err != nil {
		cleanupErr = errors.Join(cleanupErr, errors.New("TRANSPARENT_UPSTREAM_CLOSE_UNCONFIRMED"), err)
	}
	if t.wire != nil {
		if err := t.publishTCPHostReceipt(terminal, cancelled, cleanupErr); err != nil {
			t.c.recordSourceFailure(err)
			_ = t.gap("transparent_tcp_receipt_unconfirmed")
		}
	}
	if cleanupErr != nil {
		t.c.recordSourceFailure(cleanupErr)
		_ = t.gap("transparent_tunnel_cleanup_unconfirmed")
		_ = t.event("network.tunnel_retirement_unknown", "unknown", cleanupErr.Error())
		return
	}
	if err := t.event("network.tunnel_closed", "closed", terminal); err != nil {
		t.c.recordSourceFailure(err)
	}
}

func (n *Netplane) connectTransparent(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	protocol, target, err := transparentTarget(r)
	if err == nil && protocol == "unclassified" && (c.capture == nil || !c.capture.GatewayTCP) {
		err = errors.New("TRANSPARENT_GATEWAY_SOURCE_REQUIRED")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	n.connectStream(l, c, w, r, protocol, target, "")
}

// The byte/HTTP/TLS producer is shared; its immutable endpoint provenance is not.
func (n *Netplane) connectStream(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request, protocol string, original netip.AddrPort, applicationEndpoint string) {
	var err error
	identities := r.Header.Values(transparentConnectionHeader)
	if len(identities) != 1 || len(identities[0]) != 32 || strings.Trim(identities[0], "0123456789abcdef") != "" {
		http.Error(w, "TRANSPARENT_CONNECTION_ID_INVALID", http.StatusBadRequest)
		return
	}
	initialPrefixLength := 0
	if values, present := r.Header[http.CanonicalHeaderKey(transparentInitialPrefixHeader)]; present {
		if len(values) != 1 {
			http.Error(w, "TRANSPARENT_INITIAL_PREFIX_INVALID", http.StatusBadRequest)
			return
		}
		initialPrefixLength, err = strconv.Atoi(values[0])
		if err != nil || initialPrefixLength < 1 || initialPrefixLength > contracts.NetworkStreamChunkBytes || strconv.Itoa(initialPrefixLength) != values[0] || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			http.Error(w, "TRANSPARENT_INITIAL_PREFIX_INVALID", http.StatusBadRequest)
			return
		}
	}
	if !c.enterSource() {
		http.Error(w, "binding sealed", http.StatusServiceUnavailable)
		return
	}
	defer c.leaveSource()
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
	t := newTransparentIngress(n, l, c, protocol, original)
	defer t.close()
	t.applicationEndpoint = applicationEndpoint
	// A native stream can arrive unclassified and reveal TLS only after its
	// first client byte. Endpoint trust belongs to this transport regardless
	// of when its application protocol becomes known.
	upstreamTLS, err := n.upstreamRouteTLS(c, t.endpoint())
	if err != nil {
		c.recordSourceFailure(err)
		return
	}
	if upstreamTLS != nil {
		config := t.transport.TLSClientConfig.Clone()
		config.RootCAs = upstreamTLS.RootCAs
		t.transport.TLSClientConfig = config
	}
	t.nativeConnectionID = identities[0]
	if err = n.identifySource(c, t.id, t.nativeConnectionID); err != nil {
		c.recordSourceFailure(err)
		return
	}
	c.registerLiveInputOwner(t)
	// Only this fresh original carrier owns offset-zero TCP observations.
	// Nested HTTP CONNECT children retain the native ID but a different layer.
	t.wire = vpntunnel.NewTCPStreamObserver(tcpHostStreamProducer, false)
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(t.ctx, func() {
		defer close(cancelDone)
		if protocol != "opaque" {
			_ = t.gap("transparent_tunnel_cancelled")
		}
		_ = raw.Close()
		t.close()
	})
	terminal := "tunnel_not_established"
	defer func() {
		cancelled := t.ctx.Err() != nil
		// The cancellation callback can publish source facts. Its actual
		// completion belongs to this ingress, before leaveSource retires it.
		if !stop() {
			<-cancelDone
		}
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
	source := net.Conn(&transparentSourceConn{Conn: &bufferedConn{Conn: raw, reader: rw.Reader}, owner: t})
	prefixHandedOff := false
	if initialPrefixLength != 0 {
		prefix := t.protocolPrefix()
		defer prefix.close()
		if !prefix.reserve(initialPrefixLength) {
			terminal = "transparent_initial_prefix_budget_exhausted"
			_ = t.gap(terminal)
			return
		}
		replay := &protocolReplayConn{Conn: source, prefix: prefix}
		source = replay
		defer func() {
			if prefixHandedOff || prefix.Len() == 0 {
				return
			}
			// A short read or failed ACK still owns the bytes already observed.
			// Retain them without dialing or claiming the handshake succeeded.
			t.mu.Lock()
			t.opaqueLayer = transportLayerTCP
			t.mu.Unlock()
			_ = t.gap("transparent_initial_prefix_unconfirmed")
			capture := newOpaqueCapture(t)
			reader := capture.reader("device_to_upstream", replay)
			captureUnrelayedPrefix(reader, replay)
			wire := t.wire.Snapshot()
			reader.facts.ReadEOF = wire.ReadEOF && t.ctx.Err() == nil
			reader.facts.ReadError = wire.ReadError
			capture.retire(reader.finish(0, nil), opaqueDirectionFacts{Direction: "upstream_to_device"}, terminal)
		}()
		if err = raw.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			terminal = "transparent_initial_prefix_deadline_failed"
			return
		}
		// The authenticated source has already read these exact bytes and sends
		// them before waiting for ACK. Other sources do not wait for a prefix.
		prefix.data = prefix.data[:initialPrefixLength]
		var count int
		count, err = io.ReadFull(replay.Conn, prefix.data)
		prefix.data = prefix.data[:count]
		if err != nil {
			terminal = "transparent_initial_prefix_read_failed"
			return
		}
		if err = raw.SetReadDeadline(time.Time{}); err != nil {
			terminal = "transparent_initial_prefix_deadline_failed"
			return
		}
	}
	terminal = "transparent_connect_handshake_delivery_failed"
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n" + transparentProtocolHeader + ": " + protocol + "\r\n" + transparentConnectionHeader + ": " + t.nativeConnectionID + "\r\n\r\n"); err != nil {
		return
	}
	if err = rw.Flush(); err != nil {
		return
	}
	prefixHandedOff = true
	if protocol == "opaque" {
		terminal = t.relayOpaque(source, transportLayerTCP, nil)
		return
	}
	if protocol == "unclassified" {
		terminal = t.serveGatewayTCP(source)
		return
	}
	terminal = t.serveHTTP(source)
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
		case *gatewayClientConn:
			conn = typed.Conn
		case *transparentSourceConn:
			conn = typed.Conn
		case *transparentUpstreamConn:
			conn = typed.Conn
		case *tlsRecordBoundaryConn:
			conn = typed.Conn
		default:
			if half, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = half.CloseWrite()
			}
			return
		}
	}
}

func captureUnrelayedPrefix(reader *opaqueCaptureReader, source net.Conn) {
	if replay, ok := source.(*protocolReplayConn); ok && replay.offset < replay.prefix.Len() {
		observed := replay.prefix.Bytes()[replay.offset:]
		reader.facts.ReadBytes += int64(len(observed))
		reader.captureBytes(observed)
	}
}

func (t *transparentIngress) pumpOpaque(source net.Conn) (terminal string) {
	if !t.c.enterRequest() {
		return "transparent_tunnel_draining"
	}
	defer t.c.leaveRequest()
	pump := &opaquePumpLifecycle{}
	t.mu.Lock()
	t.opaquePump = pump
	t.mu.Unlock()
	defer func() { t.mu.Lock(); pump.Returned = true; t.mu.Unlock() }()
	capture := newOpaqueCapture(t)
	outbound := opaqueDirectionFacts{Direction: "device_to_upstream"}
	inbound := opaqueDirectionFacts{Direction: "upstream_to_device"}
	defer func() { capture.retire(outbound, inbound, terminal) }()
	outboundReader := capture.reader(outbound.Direction, source)
	upstream, err := t.opaqueUpstream()
	if err != nil {
		t.mu.Lock()
		// This positive branch observation belongs to the synchronous original
		// pump. No copy task has been launched, rather than merely zero IO counts.
		pump.FailedDialWithoutRelay = upstream == nil
		t.mu.Unlock()
		// Protocol inspection already observed this prefix. Retain those real
		// bytes even if no upstream connection can accept them; no additional
		// source read or successful relay is implied.
		captureUnrelayedPrefix(outboundReader, source)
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
	t.mu.Lock()
	pump.RelayStarted = 2
	t.mu.Unlock()
	go relay(upstream, outboundReader)
	go relay(source, capture.reader(inbound.Direction, upstream))
	accept := func(result relayResult) {
		t.mu.Lock()
		pump.RelayJoined++
		t.mu.Unlock()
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
