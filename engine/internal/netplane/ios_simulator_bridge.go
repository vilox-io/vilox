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
)

type iosSimulatorBridge struct {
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
	done        chan struct{}
	workers     sync.WaitGroup
}

func (n *Netplane) newIOSSimulatorBridgeLocked(s Session, id string) (*iosSimulatorBridge, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		ln.Close()
		return nil, err
	}
	b := &iosSimulatorBridge{listener: ln, captureID: id, token: hex.EncodeToString(secret), sessionID: s.SessionID, workspaceID: s.WorkspaceID, deviceID: s.DeviceID, connections: map[net.Conn]net.Conn{}, done: make(chan struct{})}
	if n.iosSimulatorBridges == nil {
		n.iosSimulatorBridges = map[string]*iosSimulatorBridge{}
	}
	n.iosSimulatorBridges[id] = b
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
				_ = conn.Close()
				return
			}
			b.connections[conn] = nil
			b.workers.Add(1)
			n.mu.Unlock()
			go n.serveIOSSimulatorBridge(b, conn)
		}
	}()
	return b, nil
}
func (n *Netplane) serveIOSSimulatorBridge(b *iosSimulatorBridge, conn net.Conn) {
	defer b.workers.Done()
	defer conn.Close()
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
	admitted := generation != "" && generation == request.Header.Get("Vilox-Capture-Generation") && listenerLive(l) && l.current != nil && l.current.Info.BindingID == generation
	manual := admitted && l.session.Owner.Kind == "manual"
	n.mu.Unlock()
	if !admitted {
		return
	}
	request.Header.Del("Vilox-Capture-Token")
	request.Header.Del("Vilox-Capture-Id")
	request.Header.Del("Vilox-Capture-Generation")
	source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: b.sessionID, DeviceID: b.deviceID, CaptureID: b.captureID, Generation: generation}, PlanHash: b.captureID, Manual: manual}
	engine, err := n.captureProxyDial(context.Background(), source, generation, upstream)
	if err != nil {
		return
	}
	defer engine.Close()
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
			_ = engine.Close()
		}
		close(copied)
	}()
	_, _ = io.Copy(conn, engine)
	if c, ok := conn.(*net.TCPConn); ok {
		_ = c.CloseWrite()
	}
	_ = conn.Close()
	_ = engine.Close()
	<-copied
}
func (n *Netplane) configureIOSSimulatorBridge(r iosSimulatorCaptureRecord, upstream string) (uint16, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.iosSimulatorBridges[r.ID]
	if b == nil {
		return 0, errors.New("IOS_SIMULATOR_CAPTURE_ENGINE_LIFETIME_CHANGED")
	}
	b.generation, b.upstream = r.Configuration.Generation, upstream
	port := b.listener.Addr().(*net.TCPAddr).Port
	return uint16(port), nil
}
func (n *Netplane) fenceIOSSimulatorBridge(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if b := n.iosSimulatorBridges[id]; b != nil {
		b.generation = ""
	}
}
func (n *Netplane) closeIOSSimulatorBridge(ctx context.Context, id string) error {
	n.mu.Lock()
	b := n.iosSimulatorBridges[id]
	if b == nil {
		n.mu.Unlock()
		return nil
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
	var closeErr error
	closeOwned := func(closer io.Closer) {
		if err := closer.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			closeErr = errors.Join(closeErr, err)
		}
	}
	closeOwned(b.listener)
	// Both bridge sockets belong to this source. Closing only the native
	// side can leave its Engine reader waiting on an idle upstream tunnel;
	// waiting for that worker before binding retirement would deadlock.
	for _, conn := range connections {
		closeOwned(conn)
	}
	select {
	case <-b.done:
	case <-ctx.Done():
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", ctx.Err())
	}
	retired := make(chan struct{})
	go func() { b.workers.Wait(); close(retired) }()
	select {
	case <-retired:
	case <-ctx.Done():
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", ctx.Err())
	}
	if closeErr != nil {
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED: %w", closeErr)
	}
	n.mu.Lock()
	if n.iosSimulatorBridges[id] == b {
		delete(n.iosSimulatorBridges, id)
	}
	n.mu.Unlock()
	return nil
}
