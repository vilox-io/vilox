package netplane

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type captureIngressSource struct {
	Owner              contracts.NativeNetworkCaptureOwner
	PlanHash           string
	CarrierID          string
	NativeConnectionID string
	GatewayTCP         bool
	Manual             bool
}

// This listener can accept exactly one already authenticated in-process socket;
// Close wakes Serve's next Accept, without owning an unrelated platform socket.
type captureIngressListener struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *captureIngressListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	conn := l.conn
	l.conn = nil
	l.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *captureIngressListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *captureIngressListener) Addr() net.Addr { return captureIngressAddress{} }

type captureIngressAddress struct{}

func (captureIngressAddress) Network() string { return "unix" }
func (captureIngressAddress) String() string  { return "owned-capture-ingress" }

func (n *Netplane) captureProxyDial(ctx context.Context, source captureIngressSource, bindingID, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	l := n.listeners[source.Owner.NetworkSessionID]
	if n.shuttingDown || !listenerLive(l) || l.session.DeviceID != source.Owner.DeviceID {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_CAPTURE_INGRESS_OWNER_CHANGED")
	}
	b := l.current
	if b == nil || !source.Manual && b.Info.BindingID != bindingID || source.Manual && (l.session.Owner.Kind != "manual" || b.Info.OwnerScope != "manual" || b.Info.OwnerID != l.session.SessionID) || !b.Info.Ready || b.Info.State != "active" || b.ctx.Err() != nil {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_CAPTURE_INGRESS_BINDING_CHANGED")
	}
	actual := l.session.Address
	if b.Info.EndpointID != "" {
		e := l.endpoints[b.Info.AttemptID]
		if e == nil || e.closing || e.current != b {
			n.mu.Unlock()
			return nil, errors.New("NETWORK_CAPTURE_INGRESS_BINDING_CHANGED")
		}
		actual = e.info.HostAddress
	}
	if actual != address {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_CAPTURE_INGRESS_ADDRESS_CHANGED")
	}
	var guards []store.Doc
	if source.GatewayTCP {
		var err error
		guards, err = n.iosPacketRequestAdmissionLocked(ctx, l, source)
		if err != nil {
			n.mu.Unlock()
			return nil, err
		}
	}
	client, server, err := captureSocketPair()
	if err != nil {
		n.mu.Unlock()
		return nil, err
	}
	bc := n.newBoundConnLocked(l, server, b)
	bc.capture = &source
	if source.NativeConnectionID != "" {
		// The authenticated Mac bridge already has the original connection ID.
		// Persist that identity with its source, before forwarding CONNECT.
		bc.sourceNativeID = source.NativeConnectionID
		bc.sourceTunnelID = store.ID("tunnel")
	}
	if err = n.registerSourceLocked(bc, guards...); err != nil {
		n.mu.Unlock()
		server.Close()
		client.Close()
		return nil, err
	}
	l.conns[bc] = true
	n.mu.Unlock()
	single := &captureIngressListener{conn: bc, done: make(chan struct{})}
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.handle(l, w, r) }), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, ConnContext: func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, boundKey{}, bc) }, ConnState: func(c net.Conn, state http.ConnState) {
		bc.connectionState(state)
		if state == http.StateClosed || state == http.StateHijacked {
			_ = single.Close()
		}
	}}
	go func() { _ = httpServer.Serve(single); _ = single.Close() }()
	return client, nil
}
