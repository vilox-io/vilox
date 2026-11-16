package netplane

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

type hostCaptureBridge struct {
	listener    net.Listener
	captureID   string
	token       string
	generation  string // n.mu protects source admission and endpoint selection.
	upstream    string
	sessionID   string
	workspaceID string
	deviceID    string
	connections map[net.Conn]net.Conn
	closing     bool
	closeErr    error // n.mu protects closure failures until the join is durable.
	done        chan struct{}
	workers     sync.WaitGroup
}

func (n *Netplane) newHostCaptureBridgeLocked(s Session, id string) (*hostCaptureBridge, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		ln.Close()
		return nil, err
	}
	b := &hostCaptureBridge{listener: ln, captureID: id, token: hex.EncodeToString(secret), sessionID: s.SessionID, workspaceID: s.WorkspaceID, deviceID: s.DeviceID, connections: map[net.Conn]net.Conn{}, done: make(chan struct{})}
	if n.hostCaptureBridges == nil {
		n.hostCaptureBridges = map[string]*hostCaptureBridge{}
	}
	n.hostCaptureBridges[id] = b
	go func() {
		defer close(b.done)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			n.mu.Lock()
			if b.closing {
				n.mu.Unlock()
				n.closeHostCaptureSocket(b, conn)
				return
			}
			b.connections[conn] = nil
			b.workers.Add(1)
			n.mu.Unlock()
			go n.serveHostCaptureBridge(b, conn)
		}
	}()
	return b, nil
}
func (n *Netplane) serveHostCaptureBridge(b *hostCaptureBridge, conn net.Conn) {
	defer b.workers.Done()
	defer n.closeHostCaptureSocket(b, conn)
	defer func() { n.mu.Lock(); delete(b.connections, conn); n.mu.Unlock() }()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(io.LimitReader(conn, 65537))
	request, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	if request.Method != http.MethodConnect || subtle.ConstantTimeCompare([]byte(request.Header.Get("Vilox-Capture-Token")), []byte(b.token)) != 1 || request.Header.Get("Vilox-Capture-Id") != b.captureID {
		return
	}
	n.mu.Lock()
	generation, upstream := b.generation, b.upstream
	l := n.listeners[b.sessionID]
	manual := listenerLive(l) && l.session.Owner.Kind == "manual"
	source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: b.sessionID, DeviceID: b.deviceID, CaptureID: b.captureID, Generation: generation}, PlanHash: b.captureID, Manual: manual}
	admitted := generation != "" && generation == request.Header.Get("Vilox-Capture-Generation") && n.hostCaptureRequestAdmissionLocked(l, source) == nil
	n.mu.Unlock()
	if !admitted {
		return
	}
	request.Header.Del("Vilox-Capture-Token")
	request.Header.Del("Vilox-Capture-Id")
	request.Header.Del("Vilox-Capture-Generation")
	engine, err := n.captureProxyDial(context.Background(), source, generation, upstream)
	if err != nil {
		return
	}
	defer n.closeHostCaptureSocket(b, engine)
	n.mu.Lock()
	if b.closing {
		n.mu.Unlock()
		return
	}
	b.connections[conn] = engine
	n.mu.Unlock()
	if err = request.Write(engine); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	// ReadRequest's bounded header reader must not bound subsequent traffic.
	buffered := reader.Buffered()
	prefix := make([]byte, buffered)
	if _, err = io.ReadFull(reader, prefix); err != nil {
		return
	}
	if len(prefix) > 0 {
		if _, err = engine.Write(prefix); err != nil {
			return
		}
	}
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(engine, conn)
		if c, ok := engine.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		} else {
			n.closeHostCaptureSocket(b, engine)
		}
		close(copied)
	}()
	_, _ = io.Copy(conn, engine)
	if c, ok := conn.(*net.TCPConn); ok {
		_ = c.CloseWrite()
	}
	n.closeHostCaptureSocket(b, conn)
	n.closeHostCaptureSocket(b, engine)
	<-copied
}
func (n *Netplane) configureHostCaptureBridge(r hostCaptureRecord, upstream string) (uint16, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.hostCaptureBridges[r.ID]
	if b == nil {
		return 0, errors.New("HOST_CAPTURE_ENGINE_LIFETIME_CHANGED")
	}
	// Source admission remains fenced until the exact add receipt and own lease
	// commit. Preparing a request must not publish a new ingress generation.
	b.generation, b.upstream = "", upstream
	port := b.listener.Addr().(*net.TCPAddr).Port
	return uint16(port), nil
}
func (n *Netplane) fenceHostCaptureBridge(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if b := n.hostCaptureBridges[id]; b != nil {
		b.generation = ""
	}
}

// Caller owns the capture entry lock; shutdown takes it independently of SDK
// settlement. The map remains the retry owner until the real join is durable.
func (n *Netplane) closeHostCaptureBridge(ctx context.Context, id string) error {
	n.mu.Lock()
	b := n.hostCaptureBridges[id]
	if b == nil {
		n.mu.Unlock()
		return errors.New("HOST_CAPTURE_ENGINE_LIFETIME_CHANGED")
	}
	b.generation, b.closing = "", true
	connections := make([]net.Conn, 0, 2*len(b.connections))
	for conn, engine := range b.connections {
		connections = append(connections, conn)
		if engine != nil {
			connections = append(connections, engine)
		}
	}
	n.mu.Unlock()
	n.closeHostCaptureSocket(b, b.listener)
	// Both sockets are owned: the Engine reader may otherwise remain idle while
	// its native peer is closed and prevent this worker from joining.
	for _, conn := range connections {
		n.closeHostCaptureSocket(b, conn)
	}
	select {
	case <-b.done:
	case <-ctx.Done():
		return fmt.Errorf("HOST_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", ctx.Err())
	}
	retired := make(chan struct{})
	go func() { b.workers.Wait(); close(retired) }()
	select {
	case <-retired:
	case <-ctx.Done():
		return fmt.Errorf("HOST_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", ctx.Err())
	}
	n.mu.Lock()
	closeErr := b.closeErr
	n.mu.Unlock()
	if closeErr != nil {
		return fmt.Errorf("HOST_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", closeErr)
	}

	// Reload the original record and its separate cursor; never overwrite a
	// journal import or reconstruct ownership from the currently selected rules.
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	var r hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(persist, "host_capture", b.captureID, b.workspaceID, &r)
	if err != nil {
		return err
	}
	if r.ID != b.captureID || r.WorkspaceID != b.workspaceID || r.SessionID != b.sessionID || r.DeviceID != b.deviceID || r.Configuration.CaptureID != b.captureID || r.Configuration.SessionID != b.sessionID || r.Configuration.IngressToken != b.token || int(r.Configuration.ProxyPort) != b.listener.Addr().(*net.TCPAddr).Port {
		return errors.New("HOST_CAPTURE_BRIDGE_OWNER_CHANGED")
	}
	if err = n.loadHostCaptureCursor(persist, &r); err != nil {
		return err
	}
	if r.BridgeJoinedAt == "" {
		r.BridgeJoinedAt = store.Now()
		if err = n.saveHostCaptureRecord(persist, r, revision, "network.host_capture_bridge_joined"); err != nil {
			return err
		}
	}
	n.mu.Lock()
	if n.hostCaptureBridges[id] == b {
		delete(n.hostCaptureBridges, id)
	}
	n.mu.Unlock()
	return nil
}

func (n *Netplane) closeHostCaptureSocket(b *hostCaptureBridge, closer io.Closer) {
	if err := closer.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		n.mu.Lock()
		b.closeErr = errors.Join(b.closeErr, err)
		n.mu.Unlock()
	}
}

func (n *Netplane) activateHostCaptureBridge(r hostCaptureRecord) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.hostCaptureBridges[r.ID]
	if b == nil || b.closing || b.sessionID != r.SessionID || b.workspaceID != r.WorkspaceID || b.deviceID != r.DeviceID || b.upstream != r.EndpointAddress || b.token != r.Configuration.IngressToken || uint16(b.listener.Addr().(*net.TCPAddr).Port) != r.Configuration.ProxyPort {
		return errors.New("HOST_CAPTURE_BRIDGE_OWNER_CHANGED")
	}
	b.generation = r.Configuration.Generation
	return nil
}
func (n *Netplane) hostCaptureBridgeAdmitted(r hostCaptureRecord) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.hostCaptureBridges[r.ID]
	return b != nil && !b.closing && b.generation == r.Configuration.Generation && b.sessionID == r.SessionID && b.workspaceID == r.WorkspaceID && b.deviceID == r.DeviceID && b.upstream == r.EndpointAddress && b.token == r.Configuration.IngressToken
}

// Called with n.mu held both for a new authenticated carrier connection and
// for each request's rules lease. Source generation identifies the producer;
// the listener's current rules binding may advance without replacing it.
func (n *Netplane) hostCaptureRequestAdmissionLocked(l *listener, source captureIngressSource) error {
	if !listenerLive(l) || l.current == nil || l.closing || l.retiring || n.shuttingDown {
		return errors.New("HOST_CAPTURE_SOURCE_NOT_ACTIVE")
	}
	s := l.session
	if source.Owner.NetworkSessionID != s.SessionID || source.Owner.DeviceID != s.DeviceID || source.Owner.CaptureID != s.Capture.Facts.HostCaptureID || source.PlanHash != source.Owner.CaptureID || source.Owner.Generation == "" || source.Manual != (s.Owner.Kind == "manual") {
		return errors.New("HOST_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	var r hostCaptureRecord
	if _, err := n.DB.GetInWorkspace(context.Background(), "host_capture", source.Owner.CaptureID, s.WorkspaceID, &r); err != nil {
		return err
	}
	// Checkpoint control keeps the same active source/lease. Requests already
	// delivered before its marker must still reach their real Flow publisher;
	// rejecting them while the short writer runs would create a capture gap.
	if r.ID != source.Owner.CaptureID || r.WorkspaceID != s.WorkspaceID || r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash || r.Configuration.Generation != source.Owner.Generation || r.Configuration.CaptureID != r.ID || r.Configuration.SessionID != s.SessionID || r.SourceOperationID == "" || r.State != "active" || r.Pending != "" && !hostCaptureCheckpointWriter(r.Pending) || r.Registry.ProviderEpoch == "" {
		return errors.New("HOST_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	lease, _, err := n.hostCaptureLease(context.Background(), r)
	if err != nil {
		return err
	}
	principal := sessionPrincipal(s)
	scope := s.Capture.Scope
	if lease.State != "active" || lease.ConfigurationHash != iossimcapture.ConfigurationIdentity(r.Configuration) || principal == "" || s.Capture.Grant.ScopeHash != r.ScopeHash || captureHash(s.Capture.Grant.Scope) != r.ScopeHash || captureHash(scope) != r.ScopeHash || scope.WorkspaceID != s.WorkspaceID || scope.SessionID != s.SessionID || scope.DeviceID != s.DeviceID || s.Capture.Grant.ApprovedBy != principal {
		return errors.New("HOST_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	switch s.Owner.Kind {
	case "manual":
		if s.Capture.GrantedRunID != "" || scope.Authority.Kind == "manual" && scope.Authority.PrincipalID != principal {
			return errors.New("HOST_CAPTURE_SOURCE_GRANT_CHANGED")
		}
	case "run":
		if s.Owner.RunID == "" || s.Owner.DefinitionHash == "" || scope.Authority.Kind != "definition" || scope.Authority.DefinitionHash != s.Owner.DefinitionHash || s.Capture.GrantedRunID != s.Owner.RunID || s.Handover.RunOwner != s.Owner || l.current.Info.EndpointID == "" || l.current.Info.OwnerScope != "run" || l.current.Info.OwnerID != s.Owner.RunID {
			return errors.New("HOST_CAPTURE_SOURCE_GRANT_CHANGED")
		}
	default:
		return errors.New("HOST_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	endpoint := s.Address
	if l.current.Info.EndpointID != "" {
		e := l.endpoints[l.current.Info.AttemptID]
		if e == nil || e.closing || e.current != l.current || e.info.EndpointID != l.current.Info.EndpointID || e.info.WorkspaceID != s.WorkspaceID || e.info.SessionID != s.SessionID || e.info.DeviceID != s.DeviceID || e.info.RunID != s.Owner.RunID || e.info.AttemptID != l.current.Info.AttemptID || e.info.BindingID != l.current.Info.BindingID || e.info.DefinitionHash != s.Owner.DefinitionHash || e.info.State != "active" {
			return errors.New("HOST_CAPTURE_SOURCE_ENDPOINT_CHANGED")
		}
		endpoint = e.info.HostAddress
	}
	b := n.hostCaptureBridges[r.ID]
	if b == nil || b.closing || b.sessionID != s.SessionID || b.workspaceID != s.WorkspaceID || b.deviceID != s.DeviceID || b.generation != r.Configuration.Generation || b.token != r.Configuration.IngressToken || b.upstream != r.EndpointAddress || r.EndpointAddress != endpoint || uint16(b.listener.Addr().(*net.TCPAddr).Port) != r.Configuration.ProxyPort {
		return errors.New("HOST_CAPTURE_SOURCE_ENDPOINT_CHANGED")
	}
	return nil
}
