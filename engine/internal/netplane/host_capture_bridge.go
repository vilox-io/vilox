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
	"log/slog"
	"net"
	"net/http"
	"strings"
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
	addServing  *hostCaptureAddAdmission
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
	connectionID := request.Header.Get(transparentConnectionHeader)
	reportFailure := func(stage string, err error) {
		if len(connectionID) == 32 && strings.Trim(connectionID, "0123456789abcdef") == "" {
			slog.Warn("Mac capture ingress did not reach relay", "captureId", b.captureID, "connectionId", connectionID, "stage", stage, "error", err)
		}
	}
	n.mu.Lock()
	generation, upstream := b.generation, b.upstream
	if generation == "" && b.addServing != nil {
		generation = b.addServing.generation
	}
	l := n.listeners[b.sessionID]
	manual := listenerLive(l) && l.session.Owner.Kind == "manual"
	source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: b.sessionID, DeviceID: b.deviceID, CaptureID: b.captureID, Generation: generation}, PlanHash: b.captureID, Manual: manual}
	if generation != "" && generation == request.Header.Get("Vilox-Capture-Generation") {
		err = n.hostCaptureRequestAdmissionLocked(l, source)
	} else {
		err = errors.New("HOST_CAPTURE_SOURCE_GENERATION_CHANGED")
	}
	n.mu.Unlock()
	if err != nil {
		reportFailure("source_admission", err)
		return
	}
	request.Header.Del("Vilox-Capture-Token")
	request.Header.Del("Vilox-Capture-Id")
	request.Header.Del("Vilox-Capture-Generation")
	engine, err := n.captureProxyDial(context.Background(), source, generation, upstream)
	if err != nil {
		reportFailure("engine_ingress", err)
		return
	}
	defer n.closeHostCaptureSocket(b, engine)
	n.mu.Lock()
	if b.closing {
		n.mu.Unlock()
		reportFailure("bridge_closing", nil)
		return
	}
	b.connections[conn] = engine
	n.mu.Unlock()
	if err = request.Write(engine); err != nil {
		reportFailure("connect_forward", err)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	// ReadRequest's bounded header reader must not bound subsequent traffic.
	buffered := reader.Buffered()
	prefix := make([]byte, buffered)
	if _, err = io.ReadFull(reader, prefix); err != nil {
		reportFailure("prefix_read", err)
		return
	}
	if len(prefix) > 0 {
		if _, err = engine.Write(prefix); err != nil {
			reportFailure("prefix_forward", err)
			return
		}
	}
	var abortOnce sync.Once
	abort := func() {
		abortOnce.Do(func() {
			n.closeHostCaptureSocket(b, conn)
			n.closeHostCaptureSocket(b, engine)
		})
	}
	copyDirection := func(dst, src net.Conn) {
		if _, err := io.Copy(dst, src); err != nil {
			abort()
			return
		}
		writer, err := tunnelHTTPWriteCloser(dst)
		if err != nil || writer.CloseWrite() != nil {
			abort()
		}
	}
	// Engine sends its FIN before draining the client's TLS and TCP tail.
	// Forward that FIN without closing the socket the client still writes to.
	// Session shutdown can still close both registered sockets and join us.
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		copyDirection(engine, conn)
	}()
	copyDirection(conn, engine)
	<-clientDone
}
func (n *Netplane) configureHostCaptureBridge(r hostCaptureRecord, upstream string) (uint16, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.hostCaptureBridges[r.ID]
	if b == nil {
		return 0, errors.New("HOST_CAPTURE_ENGINE_LIFETIME_CHANGED")
	}
	// Preparing alone grants no ingress. The original writer's admission may
	// serve its exact source before native completion publishes generation.
	b.generation, b.upstream = "", upstream
	b.addServing = nil
	port := b.listener.Addr().(*net.TCPAddr).Port
	return uint16(port), nil
}
func (n *Netplane) fenceHostCaptureBridge(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if b := n.hostCaptureBridges[id]; b != nil {
		b.generation = ""
		b.addServing = nil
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
	b.addServing = nil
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

// The caller holds n.mu across the completed add CAS and this promotion.
func (n *Netplane) activateHostCaptureBridgeLocked(r hostCaptureRecord) error {
	b := n.hostCaptureBridges[r.ID]
	if b == nil || b.closing || b.sessionID != r.SessionID || b.workspaceID != r.WorkspaceID || b.deviceID != r.DeviceID || b.upstream != r.EndpointAddress || b.token != r.Configuration.IngressToken || uint16(b.listener.Addr().(*net.TCPAddr).Port) != r.Configuration.ProxyPort {
		return errors.New("HOST_CAPTURE_BRIDGE_OWNER_CHANGED")
	}
	b.generation = r.Configuration.Generation
	b.addServing = nil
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
	return n.hostCaptureSourceAdmissionLocked(l, source, true)
}

// Control/readiness consumers require native completion and ProviderEpoch;
// the private pending-add permission belongs only to the data path.
func (n *Netplane) hostCaptureActiveRequestAdmissionLocked(l *listener, source captureIngressSource) error {
	return n.hostCaptureSourceAdmissionLocked(l, source, false)
}

func (n *Netplane) hostCaptureSourceAdmissionLocked(l *listener, source captureIngressSource, allowAdd bool) (err error) {
	if allowAdd {
		defer func() {
			if err != nil {
				if b := n.hostCaptureBridges[source.Owner.CaptureID]; b != nil && b.addServing != nil && b.addServing.generation == source.Owner.Generation {
					b.addServing = nil
				}
			}
		}()
	}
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
	if r.ID != source.Owner.CaptureID || r.WorkspaceID != s.WorkspaceID || r.SessionID != s.SessionID || r.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash || r.Configuration.Generation != source.Owner.Generation || r.Configuration.CaptureID != r.ID || r.Configuration.SessionID != s.SessionID || r.SourceOperationID == "" {
		return errors.New("HOST_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	lease, _, err := n.hostCaptureLease(context.Background(), r)
	if err != nil {
		return err
	}
	if err := n.hostCaptureRequestOwnerLocked(l, r, lease); err != nil {
		return err
	}
	b := n.hostCaptureBridges[r.ID]
	// A checkpoint writer preserves the same completed active source/lease.
	if r.State == "active" && (r.Pending == "" || hostCaptureCheckpointWriter(r.Pending)) && r.Registry.ProviderEpoch != "" && lease.State == "active" && b.generation == r.Configuration.Generation {
		return nil
	}
	if allowAdd {
		return n.validateHostCaptureAddAdmissionLocked(context.Background(), l, r, lease)
	}
	return errors.New("HOST_CAPTURE_SOURCE_NOT_ACTIVE")
}

// Shared identity, approved scope, credentials and endpoint checks apply to
// both native-completed activation and the original pending add writer.
func (n *Netplane) hostCaptureRequestOwnerLocked(l *listener, r hostCaptureRecord, lease hostCaptureLease) error {
	s := l.session
	principal := sessionPrincipal(s)
	scope := s.Capture.Scope
	if lease.ConfigurationHash != iossimcapture.ConfigurationIdentity(r.Configuration) || principal == "" || s.Capture.Grant.ScopeHash != r.ScopeHash || captureHash(s.Capture.Grant.Scope) != r.ScopeHash || captureHash(scope) != r.ScopeHash || scope.WorkspaceID != s.WorkspaceID || scope.SessionID != s.SessionID || scope.DeviceID != s.DeviceID || s.Capture.Grant.ApprovedBy != principal {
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
	if b == nil || b.closing || b.sessionID != s.SessionID || b.workspaceID != s.WorkspaceID || b.deviceID != s.DeviceID || b.token != r.Configuration.IngressToken || b.upstream != r.EndpointAddress || r.EndpointAddress != endpoint || uint16(b.listener.Addr().(*net.TCPAddr).Port) != r.Configuration.ProxyPort {
		return errors.New("HOST_CAPTURE_SOURCE_ENDPOINT_CHANGED")
	}
	return nil
}
