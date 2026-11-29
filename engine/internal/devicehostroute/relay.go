package devicehostroute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Selection identifies the immutable service owner, not an App or a native VPN.
type Selection struct {
	Route     contracts.HostServiceRoute `json:"route"`
	OwnerHash string                     `json:"ownerHash"`
}

type CaptureConnection struct {
	Selection
	AttachmentID string
	ConnectionID string
	Conn         net.Conn
}

// CaptureAccept runs synchronously at socket admission. A successful consumer
// freezes its binding here and owns its producers until Serve returns. Serve
// and Drain return cleanup failures, rather than ordinary peer I/O errors.
type CaptureAccept func(CaptureConnection) (CaptureStream, error)
type CaptureStream struct {
	Serve func() error
	Drain func(context.Context) error
}

type relayCapture struct {
	id     string
	accept CaptureAccept
}

type relay struct {
	id                 string
	listener           net.Listener
	upstream           string
	selection          Selection
	manager            *Manager
	mu                 sync.Mutex
	closing            bool
	stopping           bool
	capture            *relayCapture
	lease              string
	attachments        map[string]bool
	connections        map[string]*relayConnection
	upstreamAdmissions map[string]*upstreamAdmission
	done               chan struct{}
	closeErr           error
}

type relayConnection struct {
	id, attachment   string
	upstreamUse      *UpstreamUse
	source, upstream net.Conn
	stream           *CaptureStream
	admissionErr     error
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	mu               sync.Mutex
	closeErr         error
}

type relayReceipt struct {
	RelayID, RouteID, OwnerHash, CarrierAddress string
	State, ProofRef                             string
}

func routeOwner(r record) string {
	// Readiness and closure update these fields; none may change the target or
	// the original carrier generation admitted by Create.
	r.State, r.Operation, r.ProofRef, r.ErrorCode, r.UpdatedAt = "", "", "", "", ""
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (m *Manager) reserveRelay(ctx context.Context, upstream string) (*relay, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if err := m.relayPortAvailable(ctx, ln.Addr().String()); err != nil {
		closed := ln.Close()
		if errors.Is(closed, net.ErrClosed) {
			closed = nil
		}
		return nil, errors.Join(err, closed)
	}
	return &relay{id: store.ID("host_route_relay"), listener: ln, upstream: upstream, manager: m,
		attachments: map[string]bool{}, connections: map[string]*relayConnection{}, done: make(chan struct{})}, nil
}

func (m *Manager) relayPortAvailable(ctx context.Context, address string) error {
	rows, err := m.db.List(ctx, "host_service_route", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var previous record
		if err := json.Unmarshal(raw, &previous); err != nil {
			return err
		}
		if previous.CarrierAddress != address {
			continue
		}
		// A removed listener alone does not retire its device reverse mapping.
		// Reusing its port before exact closure could route old traffic into a
		// new owner's socket. The held listener excludes concurrent allocation.
		route, err := m.Get(ctx, previous.WorkspaceID, previous.RouteID)
		if err != nil || route.State != "closed" {
			return errors.Join(errors.New("HOST_ROUTE_RELAY_PORT_OWNER_UNRESOLVED"), err)
		}
	}
	return nil
}

func relayDoc(r record) store.Doc {
	return store.Doc{Kind: "host_route_relay", ID: r.RelayID, Workspace: r.WorkspaceID, CreateOnly: true,
		Value: relayReceipt{RelayID: r.RelayID, RouteID: r.RouteID, OwnerHash: routeOwner(r), CarrierAddress: r.CarrierAddress, State: "listening"}}
}

func (m *Manager) startRelay(r record, live *relay) {
	live.selection = Selection{Route: r.HostServiceRoute, OwnerHash: routeOwner(r)}
	m.mu.Lock()
	m.relays[r.RouteID] = live
	m.mu.Unlock()
	go live.serve()
}

func (r *relay) serve() {
	defer close(r.done)
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for key, a := range r.upstreamAdmissions {
			a.err = errors.Join(errors.New("HOST_ROUTE_UPSTREAM_ADMISSION_UNCONFIRMED"), r.closeErr)
			close(a.done)
			delete(r.upstreamAdmissions, key)
		}
	}()
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			r.mu.Lock()
			if !r.stopping {
				r.closeErr = errors.Join(r.closeErr, err)
			}
			r.mu.Unlock()
			return
		}
		r.mu.Lock()
		a := r.upstreamAdmissions[conn.RemoteAddr().String()]
		if a != nil {
			delete(r.upstreamAdmissions, conn.RemoteAddr().String())
		}
		if r.closing || r.closeErr != nil || r.lease != "" && r.capture == nil || a != nil && (a.canceled || r.capture != nil || r.lease != "" || len(r.attachments) != 0) {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				r.closeErr = errors.Join(r.closeErr, err)
			}
			if a != nil {
				a.err = errors.Join(errors.New("HOST_ROUTE_UPSTREAM_ADMISSION_REJECTED"), r.closeErr)
				close(a.done)
			}
			r.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		c := &relayConnection{id: store.ID("host_route_connection"), source: conn, ctx: ctx, cancel: cancel, done: make(chan struct{})}
		if a != nil {
			a.use.ConnectionID = c.id
			c.upstreamUse = &a.use
		}
		if r.capture != nil {
			c.attachment = r.capture.id
		}
		// Persist admission before the callback can allocate consumer producers.
		// Once it succeeds, no later publication can skip that consumer's Serve.
		persist, finish := context.WithTimeout(context.Background(), 5*time.Second)
		err = r.manager.db.Append(persist, r.selection.Route.WorkspaceID, "device.route_connection_opened", c.id, r.connectionData(c))
		finish()
		if err != nil {
			c.close()
			r.closeErr = errors.Join(r.closeErr, err, c.cleanupResult())
			if a != nil {
				a.err = r.closeErr
				close(a.done)
			}
			r.mu.Unlock()
			continue
		}
		if r.capture != nil {
			stream, admitErr := r.capture.accept(CaptureConnection{Selection: r.selection, AttachmentID: c.attachment, ConnectionID: c.id, Conn: conn})
			if admitErr != nil {
				c.admissionErr = admitErr
			} else {
				c.stream = &stream
			}
		}
		r.connections[c.id] = c
		if a != nil {
			close(a.done)
		}
		r.mu.Unlock()
		go r.run(c)
	}
}

func (r *relay) connectionData(c *relayConnection) map[string]any {
	data := map[string]any{"routeId": r.selection.Route.RouteID, "relayId": r.id, "connectionId": c.id, "attachmentId": c.attachment,
		"originalDestination": r.selection.Route.DeviceAddress, "dialDestination": r.upstream, "notProofOfAppIdentity": true}
	if c.upstreamUse != nil {
		data["captureUpstream"] = c.upstreamUse
	}
	return data
}

func (r *relay) run(c *relayConnection) {
	data := r.connectionData(c)
	err := c.admissionErr
	var retirement, publication error
	if err != nil {
		persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		data["error"] = err.Error()
		publication = r.manager.db.Append(persist, r.selection.Route.WorkspaceID, "device.route_capture_rejected", c.attachment, data)
		cancel()
	} else if c.stream != nil {
		err = c.stream.Serve()
		retirement = err
	} else {
		err = c.relay(r.upstream)
	}
	c.close()
	cleanup := c.cleanupResult()
	data["closed"], data["error"] = errors.Join(retirement, cleanup) == nil, errorText(errors.Join(err, cleanup))
	persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	publication = errors.Join(publication, r.manager.db.Append(persist, r.selection.Route.WorkspaceID, "device.route_connection_closed", c.id, data))
	cancel()
	r.mu.Lock()
	r.closeErr = errors.Join(r.closeErr, retirement, cleanup, publication)
	close(c.done)
	delete(r.connections, c.id)
	r.mu.Unlock()
}

func errorText(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

func (c *relayConnection) close() {
	c.cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, conn := range []net.Conn{c.source, c.upstream} {
		if conn != nil {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				c.closeErr = errors.Join(c.closeErr, err)
			}
		}
	}
}

func (c *relayConnection) cleanupResult() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

func (c *relayConnection) relay(address string) error {
	upstream, err := (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(c.ctx, "tcp", address)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.upstream = upstream
	stopped := c.ctx.Err() != nil
	c.mu.Unlock()
	if stopped {
		c.close()
		return c.ctx.Err()
	}
	type result struct{ copy, half error }
	done := make(chan result, 2)
	copyHalf := func(to, from net.Conn) {
		_, copied := io.Copy(to, from)
		var half error
		if copied == nil {
			half = to.(*net.TCPConn).CloseWrite()
		}
		done <- result{copied, half}
	}
	go copyHalf(upstream, c.source)
	go copyHalf(c.source, upstream)
	first := <-done
	if first.copy != nil || first.half != nil && !errors.Is(first.half, syscall.ENOTCONN) {
		c.close()
	}
	second := <-done
	if first.copy == nil && second.copy == nil {
		if errors.Is(first.half, syscall.ENOTCONN) {
			first.half = nil
		}
		if errors.Is(second.half, syscall.ENOTCONN) {
			second.half = nil
		}
	}
	return errors.Join(first.copy, first.half, second.copy, second.half)
}

func (r *relay) drain(ctx context.Context, connections []*relayConnection) error {
	// The consumer owns HTTP GOAWAY and active-stream drain. Start every drain
	// before joining any one consumer; raw passthrough has no protocol owner.
	// No Manager or relay mutex is held while either kind of producer retires.
	completed := make(chan error, len(connections))
	captured := 0
	for _, c := range connections {
		if c.stream == nil {
			c.close()
			continue
		}
		captured++
		go func(c *relayConnection) {
			err := c.stream.Drain(ctx)
			c.close()
			completed <- err
		}(c)
	}
	var producerErr, observationErr error
	for count := 0; count < captured; count++ {
		producerErr = errors.Join(producerErr, <-completed)
	}
	for _, c := range connections {
		select {
		case <-c.done:
		case <-ctx.Done():
			observationErr = ctx.Err()
		}
		producerErr = errors.Join(producerErr, c.cleanupResult())
	}
	// A caller can stop waiting while the connection is still retiring. The
	// next close must be able to observe its actual exit and published result.
	r.mu.Lock()
	r.closeErr = errors.Join(r.closeErr, producerErr)
	cleanup := r.closeErr
	r.mu.Unlock()
	return errors.Join(cleanup, observationErr)
}

func relayRetirementProof(id, owner string) string {
	return "host-route-relay-retired:" + id + ":" + owner
}

func (m *Manager) relayReceipt(ctx context.Context, route record) (relayReceipt, int64, error) {
	var receipt relayReceipt
	revision, err := m.db.GetInWorkspace(ctx, "host_route_relay", route.RelayID, route.WorkspaceID, &receipt)
	if err == nil && (receipt.OwnerHash != routeOwner(route) || receipt.RelayID != route.RelayID || receipt.RouteID != route.RouteID || receipt.CarrierAddress != route.CarrierAddress) {
		err = errors.New("HOST_ROUTE_RELAY_OWNER_CHANGED")
	}
	return receipt, revision, err
}

func (m *Manager) relayRetired(ctx context.Context, route record) error {
	if route.RelayID == "" {
		return nil
	}
	receipt, _, err := m.relayReceipt(ctx, route)
	if err != nil {
		return err
	}
	if receipt.State != "closed" || receipt.ProofRef != relayRetirementProof(route.RelayID, routeOwner(route)) {
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	return nil
}

// Keep the listener bound while the exact remote mapping can still target it.
// Closing it before carrier readback could hand the port to another owner.
func (m *Manager) fenceRelay(ctx context.Context, route record) error {
	if route.RelayID == "" {
		return nil
	}
	receipt, revision, err := m.relayReceipt(ctx, route)
	if err != nil {
		return err
	}
	m.mu.Lock()
	live := m.relays[route.RouteID]
	m.mu.Unlock()
	if live == nil {
		if receipt.State == "closed" && receipt.ProofRef == relayRetirementProof(route.RelayID, routeOwner(route)) {
			return nil
		}
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	if live.id != route.RelayID || live.selection.OwnerHash != routeOwner(route) {
		return errors.New("HOST_ROUTE_RELAY_OWNER_CHANGED")
	}
	live.mu.Lock()
	live.closing, live.capture = true, nil
	stopped := live.stopping
	live.mu.Unlock()
	if receipt.State == "closed" && receipt.ProofRef == relayRetirementProof(route.RelayID, routeOwner(route)) || receipt.State == "fenced" && !stopped {
		return nil
	}
	if stopped {
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	receipt.State, receipt.ProofRef = "fenced", ""
	return m.db.Batch(ctx, []store.Doc{{Kind: "host_route_relay", ID: route.RelayID, Workspace: route.WorkspaceID, Value: receipt, Expected: &revision}}, "device.route_relay_fenced", route.RouteID, receipt)
}

// stop closes the actual local producers even when their durable metadata could
// not be read or updated. Publishing their terminal receipt additionally needs
// checkStopped and the original durable owner in retireOwnedRelay.
func (r *relay) stop(ctx context.Context) error {
	return r.stopHost(ctx, true)
}

func (r *relay) checkStopped() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closeErr != nil {
		return r.closeErr
	}
	select {
	case <-r.done:
	default:
		return errors.New("HOST_ROUTE_RELAY_PRODUCER_STILL_ACTIVE")
	}
	if !r.closing || !r.stopping || r.capture != nil || len(r.connections) != 0 || len(r.upstreamAdmissions) != 0 || len(r.attachments) != 0 {
		return errors.New("HOST_ROUTE_RELAY_PRODUCER_STILL_ACTIVE")
	}
	return nil
}

// A caller that could not acquire the route's ownership lane may only stop
// local producers. It cannot race attachment receipt revisions or claim proof.
func (r *relay) forceStop(ctx context.Context) error {
	return errors.Join(errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED"), r.stopHost(ctx, false))
}

func (r *relay) stopHost(ctx context.Context, publishAttachments bool) error {
	r.mu.Lock()
	r.closing, r.stopping, r.capture = true, true, nil
	connections := make([]*relayConnection, 0, len(r.connections))
	for _, c := range r.connections {
		connections = append(connections, c)
	}
	ids := make([]string, 0, len(r.attachments))
	if publishAttachments {
		for id := range r.attachments {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	var result error
	if err := r.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		result = errors.Join(result, err)
	}
	retiring := make([]attachmentRetirement, 0, len(ids))
	for _, id := range ids {
		receipt, err := r.manager.beginAttachmentRetirement(ctx, r.selection, r.id, id)
		result = errors.Join(result, err)
		if err == nil {
			retiring = append(retiring, receipt)
		}
	}
	cleanup := r.drain(ctx, connections)
	var observationErr error
	select {
	case <-r.done:
	case <-ctx.Done():
		observationErr = ctx.Err()
	}
	// serve may have finished closing a just-accepted socket after the drain.
	r.mu.Lock()
	r.closeErr = errors.Join(r.closeErr, result)
	retirementErr := r.closeErr
	r.mu.Unlock()
	if err := errors.Join(cleanup, observationErr, retirementErr); err != nil {
		return err
	}
	for _, receipt := range retiring {
		result = errors.Join(result, r.manager.finishAttachmentRetirement(ctx, r, receipt))
	}
	return result
}

func (m *Manager) retireRelay(ctx context.Context, route record) error {
	if route.RelayID == "" {
		return nil
	}
	m.mu.Lock()
	live := m.relays[route.RouteID]
	m.mu.Unlock()
	if live == nil {
		return m.relayRetired(ctx, route)
	}
	if live.id != route.RelayID || live.selection.OwnerHash != routeOwner(route) {
		return errors.New("HOST_ROUTE_RELAY_OWNER_CHANGED")
	}
	return m.retireOwnedRelay(ctx, live)
}

// retireRelayAfterAbsence reconciles a relay owned by an interrupted Engine.
// The caller has just proven the exact remote carrier absent. The replacement
// Engine may retire durable relay state only when it also proves no local
// listener owns the carrier and every attachment producer already retired.
func (m *Manager) retireRelayAfterAbsence(ctx context.Context, route record, absenceProof string) error {
	if route.RelayID == "" || route.CarrierAddress == "" || absenceProof == "" {
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	current, closure, routeRevision, closureRevision, err := m.load(ctx, route.WorkspaceID, route.RouteID)
	if err != nil {
		return err
	}
	if current.RouteID != route.RouteID || current.WorkspaceID != route.WorkspaceID ||
		current.DeviceID != route.DeviceID || current.ResourceID != route.ResourceID ||
		current.CarrierAddress != route.CarrierAddress || current.RelayID != route.RelayID ||
		routeOwner(current) != routeOwner(route) || current.State == "closed" ||
		closure.Status == "closed" {
		return errors.New("HOST_ROUTE_RELAY_OWNER_CHANGED")
	}
	m.mu.Lock()
	live := m.relays[route.RouteID]
	m.mu.Unlock()
	if live != nil {
		return m.retireRelay(ctx, route)
	}
	receipt, revision, err := m.relayReceipt(ctx, current)
	if err != nil {
		return err
	}
	if receipt.State == "closed" && receipt.ProofRef == relayRetirementProof(route.RelayID, routeOwner(route)) {
		return nil
	}
	if receipt.State != "listening" && receipt.State != "fenced" {
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	if err := m.retiredRelayAttachments(ctx, route); err != nil {
		return err
	}
	// Binding the exact carrier proves this process does not retain the
	// predecessor's listener. Hold it only long enough to establish that fact;
	// route admission remains blocked until the closed receipt publishes.
	probe, err := net.Listen("tcp", route.CarrierAddress)
	if err != nil {
		return errors.Join(errors.New("HOST_ROUTE_RELAY_PRODUCER_STILL_ACTIVE"), err)
	}
	if err := probe.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	receipt.State, receipt.ProofRef = "closed", relayRetirementProof(route.RelayID, routeOwner(route))
	return m.db.Batch(ctx, []store.Doc{
		{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &routeRevision, ReadOnly: true},
		{Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, Expected: &closureRevision, ReadOnly: true},
		{Kind: "host_route_relay", ID: route.RelayID, Workspace: route.WorkspaceID, Value: receipt, Expected: &revision},
	}, "device.route_replacement_relay_retired", route.RouteID, map[string]any{
		"carrierAddress": route.CarrierAddress,
		"carrierProof":   absenceProof,
	})
}

// retiredRelayAttachments proves no attachment belonging to this route can
// still admit traffic. It is used only after the route lane is held and the
// exact remote carrier is absent.
func (m *Manager) retiredRelayAttachments(ctx context.Context, route record) error {
	rows, err := m.db.List(ctx, "host_route_relay_attachment", route.WorkspaceID)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var attachment attachmentReceipt
		if err := json.Unmarshal(raw, &attachment); err != nil {
			return err
		}
		if attachment.RelayID == route.RelayID && attachment.RouteID != route.RouteID {
			return errors.New("HOST_ROUTE_RELAY_ATTACHMENT_OWNER_CHANGED")
		}
		if attachment.RouteID != route.RouteID {
			continue
		}
		retired := attachment.ProducersRetired &&
			(attachment.State == "detached" || attachment.State == "never_attached")
		if attachment.AttachmentID == "" || attachment.RelayID != route.RelayID ||
			attachment.OwnerHash != routeOwner(route) || !retired {
			return errors.New("HOST_ROUTE_RELAY_ATTACHMENT_STILL_ACTIVE")
		}
	}
	return nil
}

// The caller holds this original relay's route lane. A successful actual stop
// and callback join is durable independently of remote mapping absence; it
// cannot release the route's port or close its resource by itself.
func (m *Manager) retireOwnedRelay(ctx context.Context, live *relay) error {
	if err := errors.Join(live.stop(ctx), live.checkStopped()); err != nil {
		return err
	}
	selected := live.selection
	route, resource, routeRevision, closureRevision, err := m.load(ctx, selected.Route.WorkspaceID, selected.Route.RouteID)
	if err != nil {
		return err
	}
	if selected.Route.StudioInstance != m.studio || route.StudioInstance != m.studio || live.id != route.RelayID || selected.OwnerHash != routeOwner(route) {
		return errors.New("HOST_ROUTE_RELAY_OWNER_CHANGED")
	}
	receipt, revision, err := m.relayReceipt(ctx, route)
	if err != nil {
		return err
	}
	if receipt.State == "closed" && receipt.ProofRef == relayRetirementProof(route.RelayID, routeOwner(route)) {
		return nil
	}
	receipt.State, receipt.ProofRef = "closed", relayRetirementProof(route.RelayID, receipt.OwnerHash)
	return m.db.Batch(ctx, []store.Doc{
		{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &routeRevision, ReadOnly: true},
		{Kind: "closure", ID: resource.ResourceID, Workspace: route.WorkspaceID, Expected: &closureRevision, ReadOnly: true},
		{Kind: "host_route_relay", ID: route.RelayID, Workspace: route.WorkspaceID, Value: receipt, Expected: &revision},
	}, "device.route_relay_retired", route.RouteID, receipt)
}
