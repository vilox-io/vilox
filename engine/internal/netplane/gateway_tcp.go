package netplane

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// The gateway may establish TCP before application classification. It never
// writes client bytes. Its receipt is deliberately separate from HTTP Flow's
// actual request socket and from an upstream HTTP response.
type gatewayTCP struct {
	owner              *transparentIngress
	ctx                context.Context
	cancel             context.CancelFunc
	mu                 sync.Mutex
	takeMu             sync.Mutex
	conn               net.Conn
	dialErr            error
	remote             string
	first              []byte
	readErr            error
	borrowed           bool
	retired            bool
	closeErr           error
	probeStop          bool
	clientEOFForwarded bool
	clientEOFError     string
	dialDone           chan struct{}
	readDone           chan struct{}
	firstReady         chan struct{}
	firstPeer          string
	retireOnce         sync.Once
	retireDone         chan struct{}
}

func startGatewayTCP(t *transparentIngress) *gatewayTCP {
	ctx, cancel := context.WithCancel(t.ctx)
	g := &gatewayTCP{owner: t, ctx: ctx, cancel: cancel, dialDone: make(chan struct{}), readDone: make(chan struct{}), firstReady: make(chan struct{}), retireDone: make(chan struct{})}
	go g.run()
	return g
}

func (g *gatewayTCP) run() {
	ctx, err := g.owner.n.upstreamRouteContext(g.ctx, g.owner.c, g.owner.c.binding, "")
	var conn net.Conn
	if err == nil {
		conn, _, err = g.owner.n.dialUpstream(ctx, &net.Dialer{KeepAlive: 30 * time.Second}, "tcp", g.owner.endpoint())
	}
	g.mu.Lock()
	g.conn, g.dialErr = conn, err
	if conn != nil {
		g.remote = conn.RemoteAddr().String()
	}
	stopped := g.retired
	g.mu.Unlock()
	close(g.dialDone)
	defer close(g.readDone)
	if conn == nil {
		return
	}
	if stopped {
		return
	}
	var first [1]byte
	n, readErr := io.ReadFull(conn, first[:])
	g.mu.Lock()
	g.first = append([]byte{}, first[:n]...)
	// A deadline used solely to join our own peek is not a peer read error.
	if timeout, ok := readErr.(net.Error); !(ok && timeout.Timeout() && g.probeStop) {
		g.readErr = readErr
	}
	if n != 0 && g.firstPeer == "" {
		g.firstPeer = "server"
		close(g.firstReady)
	}
	g.mu.Unlock()
}

// stopProbe joins the one original socket reader without closing a connection
// about to be handed to HTTP/TLS/opaque. No deadline decides its protocol.
func (g *gatewayTCP) stopProbe() error {
	<-g.dialDone
	g.mu.Lock()
	conn := g.conn
	g.probeStop = true
	g.mu.Unlock()
	if conn == nil {
		<-g.readDone
		return nil
	}
	select {
	case <-g.readDone:
	default:
		if err := conn.SetReadDeadline(time.Now()); err != nil {
			return err
		}
		<-g.readDone
	}
	return conn.SetReadDeadline(time.Time{})
}

func (g *gatewayTCP) take(ctx context.Context, network, destination string) (net.Conn, error) {
	g.takeMu.Lock()
	defer g.takeMu.Unlock()
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errors.New("GATEWAY_TCP_NETWORK_INVALID")
	}
	g.mu.Lock()
	retired, borrowed := g.retired, g.borrowed
	g.mu.Unlock()
	if retired {
		<-g.retireDone
		return nil, g.closeErr
	}
	if borrowed {
		return nil, nil
	}
	if destination != g.owner.endpoint() {
		// A frozen Host/SNI override was not known at early-connect time.
		return nil, g.retire()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.dialDone:
	}
	if err := g.stopProbe(); err != nil {
		g.mu.Lock()
		retired = g.retired
		g.mu.Unlock()
		if retired {
			// A concurrent Mock may have retired this unused contact while
			// stopProbe was joining its reader. Its Close is not a failure of
			// this HTTP request; successful retirement allows a normal dial.
			<-g.retireDone
			return nil, g.closeErr
		}
		return nil, errors.Join(err, g.retire())
	}
	g.mu.Lock()
	if g.retired {
		g.mu.Unlock()
		<-g.retireDone
		return nil, g.closeErr
	}
	if g.dialErr != nil {
		err := g.dialErr
		g.mu.Unlock()
		return nil, err
	}
	conn := g.conn
	if conn == nil {
		g.mu.Unlock()
		return nil, errors.New("GATEWAY_TCP_SOCKET_UNAVAILABLE")
	}
	g.borrowed = true
	first := append([]byte{}, g.first...)
	g.mu.Unlock()
	if err := g.publish(false, true); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return &bufferedConn{Conn: conn, reader: bufio.NewReader(io.MultiReader(bytes.NewReader(first), conn))}, nil
}

func (g *gatewayTCP) retire() error {
	g.retireOnce.Do(func() {
		defer close(g.retireDone)
		g.mu.Lock()
		g.retired = true
		g.mu.Unlock()
		g.cancel()
		<-g.dialDone
		g.mu.Lock()
		conn, borrowed := g.conn, g.borrowed
		g.mu.Unlock()
		if conn != nil && !borrowed {
			g.closeErr = conn.Close()
		}
		<-g.readDone
		g.closeErr = errors.Join(g.closeErr, g.publish(!borrowed && conn != nil && g.closeErr == nil, true))
	})
	<-g.retireDone
	return g.closeErr
}

// An empty client FIN rules out a later HTTP request but leaves its receive
// direction open. Forward that actual half-close to the original early socket,
// then wait only for real upstream bytes/EOF or explicit owner cancellation.
func (g *gatewayTCP) finishEmptyClient(ctx context.Context) (serverBytes bool, terminal string) {
	select {
	case <-ctx.Done():
		return false, "transparent_gateway_cancelled"
	case <-g.dialDone:
	}
	g.mu.Lock()
	conn, err := g.conn, g.dialErr
	g.mu.Unlock()
	if err != nil || conn == nil {
		return false, "transparent_gateway_upstream_unavailable_after_client_eof"
	}
	half, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		return false, "transparent_gateway_upstream_half_close_unsupported"
	}
	err = half.CloseWrite()
	g.mu.Lock()
	g.clientEOFForwarded = err == nil
	if err != nil {
		g.clientEOFError = err.Error()
	}
	g.mu.Unlock()
	if err != nil {
		return false, "transparent_gateway_upstream_half_close_failed"
	}
	select {
	case <-ctx.Done():
		return false, "transparent_gateway_cancelled"
	case <-g.firstReady:
		return true, ""
	case <-g.readDone:
		g.mu.Lock()
		observed := len(g.first) != 0
		g.mu.Unlock()
		if observed {
			return true, ""
		}
		return false, "transparent_gateway_upstream_closed_before_protocol"
	}
}

func (g *gatewayTCP) publish(socketClosed, producersJoined bool) error {
	g.mu.Lock()
	first := append([]byte{}, g.first...)
	data := map[string]any{"producer": "go_ios_gateway_early_tcp", "tunnelId": g.owner.id, "nativeConnectionId": g.owner.nativeConnectionID, "originalDestination": g.owner.originalDestination(), "dialAttemptDestination": g.owner.endpoint(), "connected": g.conn != nil && g.dialErr == nil, "actualRemote": g.remote, "phase": "preapplication", "applicationPayloadWrittenByProducer": false, "firstServerBytes": first, "firstPeer": g.firstPeer, "socketTransferred": g.borrowed, "socketClosed": socketClosed, "producersJoined": producersJoined, "retirementRequested": g.retired, "clientEOFForwarded": g.clientEOFForwarded, "clientEOFError": g.clientEOFError}
	if g.dialErr != nil {
		data["connectError"] = g.dialErr.Error()
	}
	if g.readErr != nil {
		data["serverReadError"] = g.readErr.Error()
	}
	g.mu.Unlock()
	h := sha256.Sum256(first)
	data["firstServerBytesSha256"] = hex.EncodeToString(h[:])
	if g.owner.c.capture != nil {
		data["captureId"] = g.owner.c.capture.Owner.CaptureID
		data["generation"] = g.owner.c.capture.Owner.Generation
		data["planHash"] = g.owner.c.capture.PlanHash
	}
	return g.owner.n.DB.Append(context.Background(), g.owner.l.workspaceID, "network.preapplication_tcp", g.owner.c.binding.Info.BindingID, data)
}

// A one-byte source read starts before protocol selection. Replay consumes that
// same result; a server-first decision neither discards nor duplicates it.
type gatewayClientConn struct {
	net.Conn
	done  chan struct{}
	first [1]byte
	n     int
	err   error
	once  sync.Once
}

func (c *gatewayClientConn) CloseWrite() error {
	writer, err := tunnelHTTPWriteCloser(c.Conn)
	if err != nil {
		return err
	}
	return writer.CloseWrite()
}

func (c *gatewayClientConn) Read(raw []byte) (int, error) {
	if len(raw) == 0 {
		return 0, nil
	}
	first := false
	c.once.Do(func() { first = true })
	if first {
		<-c.done
		if c.n != 0 {
			return copy(raw, c.first[:c.n]), c.err
		}
		return 0, c.err
	}
	return c.Conn.Read(raw)
}

func (t *transparentIngress) serveGatewayTCP(source net.Conn) string {
	g := startGatewayTCP(t)
	t.mu.Lock()
	t.gateway = g
	t.mu.Unlock()
	client := &gatewayClientConn{Conn: source, done: make(chan struct{})}
	go func() {
		client.n, client.err = source.Read(client.first[:])
		g.mu.Lock()
		if client.n != 0 && g.firstPeer == "" {
			g.firstPeer = "client"
			close(g.firstReady)
		}
		g.mu.Unlock()
		close(client.done)
	}()
	defer func() {
		_ = client.Close()
		<-client.done
		if err := g.retire(); err != nil {
			t.c.recordSourceFailure(err)
		}
	}()
	select {
	case <-t.ctx.Done():
		return "transparent_gateway_cancelled"
	case <-g.firstReady:
	case <-client.done:
		if client.n == 0 {
			if client.err != io.EOF {
				return "transparent_gateway_client_read_failed"
			}
			serverBytes, terminal := g.finishEmptyClient(t.ctx)
			if !serverBytes {
				return terminal
			}
		}
	}
	g.mu.Lock()
	firstPeer := g.firstPeer
	g.mu.Unlock()
	if firstPeer == "server" {
		t.protocol = "opaque"
		return t.relayOpaque(client, transportLayerTCP, nil)
	}
	<-client.done
	// The first actual client byte wins. Connecting and the original server
	// reader remain independently owned until request dial or Mock retirement.
	if client.first[0] == 0x16 {
		t.protocol = "tls"
		return t.serveHTTP(client)
	}
	prefix := t.protocolPrefix()
	defer prefix.close()
	if !prefix.reserve(4096) {
		return "transparent_gateway_prefix_budget_exhausted"
	}
	replay := &protocolReplayConn{Conn: client, prefix: prefix}
	httpProtocol, _, _ := inspectApplicationHTTP(bufio.NewReader(&protocolPrefixReader{reader: client, prefix: prefix}))
	if !httpProtocol {
		t.protocol = "opaque"
		return t.relayOpaque(replay, transportLayerTCP, nil)
	}
	t.protocol = "http"
	return t.serveHTTP(replay)
}

// Called at the Mock decision before writing its response. A pending dial is
// cancelled and joined; an established unused socket is closed and joined.
// Subsequent requests on the same stream may acquire a new normal request dial.
func retireUnusedGateway(r *http.Request) error {
	if t, ok := r.Context().Value(transparentRequestKey{}).(*transparentIngress); ok {
		t.mu.Lock()
		g := t.gateway
		t.mu.Unlock()
		if g != nil {
			g.mu.Lock()
			borrowed := g.borrowed
			g.mu.Unlock()
			if !borrowed {
				return g.retire()
			}
		}
	}
	return nil
}
