package devicehostroute

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type Request struct {
	RouteID    string `json:"routeId"`
	DeviceID   string `json:"deviceId"`
	HostOrigin string `json:"hostOrigin"`
	Kind       string `json:"kind"`
	DevicePort int64  `json:"devicePort,omitempty"`
}

type record struct {
	contracts.HostServiceRoute
	PayloadHash    string `json:"payloadHash"`
	CarrierAddress string `json:"carrierAddress,omitempty"`
	RelayID        string `json:"relayId,omitempty"`
}

type receiptVersion struct{ route, closure int64 }

type Manager struct {
	db       *store.Store
	adapters map[string]Adapter
	studio   string
	// Roots returns the Engine upstream trust pool (system roots plus the
	// single Vilox CA). Set once at startup.
	Roots      func() (*x509.CertPool, error)
	locks      sync.Map
	mu         sync.Mutex
	relays     map[string]*relay
	closing    bool
	creating   int
	createIdle chan struct{}
}

func New(db *store.Store, adapters map[string]Adapter, studio string) (*Manager, error) {
	if db == nil || studio == "" {
		return nil, errors.New("DEVICE_ROUTE_OWNER_REQUIRED")
	}
	if err := db.EnsureDeviceRoutePortIndex(context.Background()); err != nil {
		return nil, err
	}
	idle := make(chan struct{})
	close(idle)
	return &Manager{db: db, adapters: adapters, studio: studio, relays: map[string]*relay{}, createIdle: idle}, nil
}

func (m *Manager) admitCreate() (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, errors.New("DEVICE_ROUTE_HOST_STOPPING")
	}
	if m.creating == 0 {
		m.createIdle = make(chan struct{})
	}
	m.creating++
	return func() {
		m.mu.Lock()
		m.creating--
		if m.creating == 0 {
			close(m.createIdle)
		}
		m.mu.Unlock()
	}, nil
}

func (m *Manager) lock(ctx context.Context, id string) (func(), error) {
	value, _ := m.locks.LoadOrStore(id, make(chan struct{}, 1))
	lane := value.(chan struct{})
	select {
	case lane <- struct{}{}:
		return func() { <-lane }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func localAddress(ip net.IP) bool {
	if ip.IsLoopback() {
		return true
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, address := range addresses {
		current, _, err := net.ParseCIDR(address.String())
		if err == nil && current.Equal(ip) {
			return true
		}
	}
	return false
}

func hostAddress(device contracts.Device, request Request) (string, string, error) {
	u, err := url.Parse(request.HostOrigin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", "", Reject("DEVICE_ROUTE_ORIGIN_INVALID")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || !localAddress(ip) {
		return "", "", Reject("DEVICE_ROUTE_EXPLICIT_LOCAL_IP_REQUIRED")
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > 65535 || strconv.Itoa(value) != port {
		return "", "", Reject("DEVICE_ROUTE_PORT_INVALID")
	}
	host := net.JoinHostPort(ip.String(), port)
	if request.Kind == "reverse" && (device.Platform == "android" || device.Platform == "harmony") {
		if u.Hostname() != "127.0.0.1" {
			return "", "", Reject("DEVICE_ROUTE_REVERSE_LOOPBACK_REQUIRED")
		}
		return host, u.Scheme, nil
	}
	// Direct routes use an actual host interface address. Only the iOS simulator
	// shares host loopback; Android/Harmony guest loopback is a different host.
	if request.Kind != "direct" || request.DevicePort != 0 ||
		device.Platform != "android" && device.Platform != "harmony" && device.Platform != "ios" ||
		device.Kind != "simulator" && device.Kind != "physical" ||
		ip.IsLoopback() && (device.Platform != "ios" || device.Kind != "simulator") {
		return "", "", Reject("DEVICE_ROUTE_RUNTIME_ADDRESS_MISMATCH")
	}
	return host, u.Scheme, nil
}

func deviceLoopback(port int64) string {
	return net.JoinHostPort("127.0.0.1", strconv.FormatInt(port, 10))
}

func (m *Manager) planReversePort(ctx context.Context, device contracts.Device, adapter ReverseAdapter, requested int64) (int64, error) {
	occupied, err := adapter.HostRoutePorts(ctx, device)
	if err != nil {
		return 0, err
	}
	if requested != 0 {
		if occupied[int(requested)] {
			return 0, Reject("DEVICE_ROUTE_PORT_BUSY")
		}
		return requested, nil
	}
	addresses, err := m.db.ReservedDeviceReverseAddresses(ctx, device.PlatformIdentityRef)
	if err != nil {
		return 0, err
	}
	reserved := make(map[string]bool, len(addresses))
	for _, address := range addresses {
		reserved[address] = true
	}
	// Choose before opening a relay or dispatching a platform operation. The
	// shared route port index still decides admission if another owner races us.
	for port := int64(49152); port <= 65535; port++ {
		if !occupied[int(port)] && !reserved[deviceLoopback(port)] {
			return port, nil
		}
	}
	return 0, Reject("DEVICE_ROUTE_PORT_SPACE_EXHAUSTED")
}

// The host socket (and HTTPS trust) is checked. This cannot prove a phone has
// connected; direct routes create only a scoped, validated address descriptor.
func verifyHost(ctx context.Context, address string, config *tls.Config) error {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var connection net.Conn
	var err error
	if config != nil {
		connection, err = (&tls.Dialer{NetDialer: dialer, Config: config.Clone()}).DialContext(ctx, "tcp", address)
	} else {
		connection, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return &Error{Code: upstreamVerifyCode(err), BeforeEffect: true, Cause: err}
	}
	return connection.Close()
}

func authorized(workspace contracts.Workspace, origin string) bool {
	for _, candidate := range workspace.BackendOrigins {
		if candidate == origin {
			return true
		}
	}
	return false
}

func binding(route contracts.HostServiceRoute) Binding {
	return Binding{RouteID: route.RouteID, DeviceID: route.DeviceID, Platform: route.Platform, RuntimeKind: route.RuntimeKind,
		PlatformIdentityRef: route.PlatformIdentityRef, DebugTarget: route.DebugTarget, BootIdentity: route.BootIdentity,
		ConnectionGeneration: route.ConnectionGeneration, Kind: route.Kind, HostAddress: route.HostAddress,
		DeviceAddress: route.DeviceAddress, Metadata: route.Metadata}
}

func (r record) carrierBinding() Binding {
	b := binding(r.HostServiceRoute)
	if r.CarrierAddress != "" {
		b.HostAddress = r.CarrierAddress
	}
	return b
}

// Inventory refreshes change presence and diagnostics without changing this
// route's carrier. Validate only admission facts, atomically with publication.
func admissionGuards(route contracts.HostServiceRoute) []store.Doc {
	return []store.Doc{
		{Kind: "workspace", ID: route.WorkspaceID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current contracts.Workspace
			if err := contracts.DecodeJSON(raw, &current); err != nil {
				return err
			}
			if current.WorkspaceID != route.WorkspaceID || !authorized(current, route.HostOrigin) {
				return errors.New("DEVICE_ROUTE_ORIGIN_NOT_AUTHORIZED")
			}
			return nil
		}},
		{Kind: "device", ID: route.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current contracts.Device
			if err := contracts.DecodeJSON(raw, &current); err != nil {
				return err
			}
			if current.DeviceID != route.DeviceID || current.Platform != route.Platform || current.Kind != route.RuntimeKind || current.PlatformIdentityRef != route.PlatformIdentityRef || current.DebugTarget != route.DebugTarget || current.BootIdentity != route.BootIdentity || current.ConnectionGeneration != route.ConnectionGeneration {
				return errors.New("DEVICE_ROUTE_DEVICE_CHANGED")
			}
			return nil
		}},
	}
}

func (m *Manager) Create(ctx context.Context, workspace string, request Request) (resultRoute contracts.HostServiceRoute, resultErr error) {
	if err := contracts.Validate("method:device.route.create", request); err != nil {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_REQUEST_INVALID")
	}
	tlsConfig, err := m.originTLSConfig(request.HostOrigin)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	finished, err := m.admitCreate()
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	defer finished()
	unlock, err := m.lock(ctx, request.RouteID)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	defer unlock()
	var ws contracts.Workspace
	_, err = m.db.Get(ctx, "workspace", workspace, &ws)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if !authorized(ws, request.HostOrigin) {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_ORIGIN_NOT_AUTHORIZED")
	}
	raw, _ := json.Marshal(request)
	digest := sha256.Sum256(raw)
	payload := hex.EncodeToString(digest[:])
	var previous record
	if _, err := m.db.Get(ctx, "host_service_route", request.RouteID, &previous); err == nil {
		if previous.WorkspaceID != workspace {
			return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_OWNER_MISMATCH")
		}
		if previous.PayloadHash != payload {
			return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_ID_PAYLOAD_MISMATCH")
		}
		if previous.State == "closed" {
			return m.Get(ctx, workspace, request.RouteID)
		}
		return previous.HostServiceRoute, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return contracts.HostServiceRoute{}, err
	}
	if err := m.db.DispatchError(); err != nil {
		return contracts.HostServiceRoute{}, err
	}
	var device contracts.Device
	_, err = m.db.Get(ctx, "device", request.DeviceID, &device)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if device.DeviceID != request.DeviceID || device.PlatformIdentityRef == "" || device.DebugTarget == "" {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_DEVICE_IDENTITY_REQUIRED")
	}
	host, scheme, err := hostAddress(device, request)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	destination, origin := host, request.HostOrigin
	devicePort := request.DevicePort
	adapter := m.adapters[device.Platform]
	if adapter == nil {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_ADAPTER_UNSUPPORTED")
	}
	if err := verifyHost(ctx, host, tlsConfig); err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if request.Kind == "reverse" {
		reverse, ok := adapter.(ReverseAdapter)
		if !ok {
			return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_PORT_INVENTORY_UNAVAILABLE")
		}
		devicePort, err = m.planReversePort(ctx, device, reverse, devicePort)
		if err != nil {
			return contracts.HostServiceRoute{}, err
		}
		destination = deviceLoopback(devicePort)
		origin = scheme + "://" + destination
	}
	// The logical service destination stays immutable. Only the owned reverse
	// carrier points at this relay; direct routes cannot be interposed here.
	var ingress *relay
	carrier := host
	if request.Kind == "reverse" {
		ingress, err = m.reserveRelay(ctx, host)
		if err != nil {
			return contracts.HostServiceRoute{}, err
		}
		carrier = ingress.listener.Addr().String()
	}
	retained := false
	defer func() {
		if ingress != nil && !retained {
			if err := ingress.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				resultErr = errors.Join(resultErr, err)
			}
		}
	}()
	metadata, err := adapter.PlanHostRoute(ctx, device, carrier, devicePort)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if metadata == nil {
		metadata = map[string]string{}
	}
	now := store.Now()
	route := contracts.HostServiceRoute{RouteID: request.RouteID, WorkspaceID: workspace, DeviceID: device.DeviceID, Platform: device.Platform,
		RuntimeKind: device.Kind, PlatformIdentityRef: device.PlatformIdentityRef, DebugTarget: device.DebugTarget, BootIdentity: device.BootIdentity,
		ConnectionGeneration: device.ConnectionGeneration, Kind: request.Kind, State: "planned", Operation: "create", HostAddress: host,
		DeviceAddress: destination, HostOrigin: request.HostOrigin, DeviceOrigin: origin, ResourceID: request.RouteID + ":host_service_route",
		StudioInstance: m.studio, Metadata: metadata, CreatedAt: now, UpdatedAt: now}
	if err := contracts.Validate("HostServiceRoute", route); err != nil {
		return route, Reject("DEVICE_ROUTE_PLAN_INVALID")
	}
	resource := contracts.ResourceClosure{ResourceID: route.ResourceID, Kind: "host_service_route", OwnerScope: "management", OwnerID: route.RouteID,
		DeviceID: route.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"routeId": route.RouteID}}
	stored := record{HostServiceRoute: route, PayloadHash: payload}
	if ingress != nil {
		stored.CarrierAddress, stored.RelayID = carrier, ingress.id
	}
	documents := append(admissionGuards(route),
		store.Doc{Kind: "host_service_route", ID: route.RouteID, Workspace: workspace, Value: stored, CreateOnly: true},
		store.Doc{Kind: "closure", ID: route.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true})
	if ingress != nil {
		documents = append(documents, relayDoc(stored))
	}
	err = m.db.Batch(ctx, documents, "device.route_planned", route.RouteID, nil)
	if err != nil {
		return route, store.DeviceRoutePortError(err)
	}
	if ingress != nil {
		m.startRelay(stored, ingress)
		retained = true
	}
	if err := ctx.Err(); err != nil {
		return m.notDispatched(route, stored, err, "DEVICE_ROUTE_NOT_DISPATCHED")
	}
	proof, err := adapter.OpenHostRoute(ctx, stored.carrierBinding())
	if err != nil {
		var failure *Error
		if errors.As(err, &failure) && failure.BeforeEffect {
			return m.notDispatched(route, stored, err, failure.Code)
		}
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_CREATE_UNCONFIRMED"
		return route, errors.Join(errors.New(route.ErrorCode), err, m.receipt(&route, payload, "unresolved", "create dispatch or readback unconfirmed", receiptVersion{1, 1}))
	}
	if proof == "" {
		err = errors.New("DEVICE_ROUTE_CARRIER_RECEIPT_MISSING")
	} else {
		err = verifyHost(ctx, route.HostAddress, tlsConfig)
	}
	if err != nil {
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_CREATE_UNCONFIRMED"
		return route, errors.Join(errors.New(route.ErrorCode), err, m.receipt(&route, payload, "unresolved", "carrier completed; host service or receipt unconfirmed", receiptVersion{1, 1}))
	}
	route.State, route.ProofRef = "ready", proof
	if err := m.receipt(&route, payload, "pending", "", receiptVersion{1, 1}); err != nil {
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_READY_NOT_PUBLISHED"
		return route, errors.Join(err, m.receipt(&route, payload, "unresolved", "carrier completed; ready publication unconfirmed", receiptVersion{1, 1}))
	}
	return route, nil
}

func (m *Manager) notDispatched(route contracts.HostServiceRoute, stored record, cause error, code string) (contracts.HostServiceRoute, error) {
	if err := m.retireRelay(context.Background(), stored); err != nil {
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_RELAY_RETIREMENT_UNCONFIRMED"
		return route, errors.Join(cause, err, m.receipt(&route, stored.PayloadHash, "unresolved", "carrier not dispatched; owned relay retirement unconfirmed", receiptVersion{1, 1}))
	}
	route.State, route.ErrorCode, route.ProofRef = "closed", code, "host-route-not-dispatched:"+route.RouteID
	return route, errors.Join(cause, m.receipt(&route, stored.PayloadHash, "closed", "", receiptVersion{1, 1}))
}

func (m *Manager) load(ctx context.Context, workspace, id string) (record, contracts.ResourceClosure, int64, int64, error) {
	var r record
	var resource contracts.ResourceClosure
	revision, err := m.db.GetInWorkspace(ctx, "host_service_route", id, workspace, &r)
	if err != nil {
		return r, resource, 0, 0, err
	}
	closureRevision, err := m.db.GetInWorkspace(ctx, "closure", r.ResourceID, workspace, &resource)
	if err != nil || resource.ResourceID != r.ResourceID || resource.Kind != "host_service_route" || resource.OwnerScope != "management" || resource.OwnerID != r.RouteID || resource.DeviceID != r.DeviceID {
		return r, resource, 0, 0, errors.New("DEVICE_ROUTE_RESOURCE_OWNER_MISMATCH")
	}
	return r, resource, revision, closureRevision, nil
}

func (m *Manager) receipt(route *contracts.HostServiceRoute, payload, status, reason string, expected receiptVersion) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	previous, resource, revision, closureRevision, err := m.load(ctx, route.WorkspaceID, route.RouteID)
	if err != nil {
		return err
	}
	if revision != expected.route || closureRevision != expected.closure || previous.PayloadHash != payload || previous.ResourceID != route.ResourceID || previous.StudioInstance != route.StudioInstance || previous.State == "closed" && route.State != "closed" {
		return errors.New("DEVICE_ROUTE_RECEIPT_OWNER_CHANGED")
	}
	if route.State == "closed" {
		if err := m.relayRetired(ctx, previous); err != nil {
			return err
		}
	}
	docs := []store.Doc{}
	if route.State == "ready" {
		docs = admissionGuards(*route)
	}
	resource.Status, resource.ProofRef, resource.Reason = status, route.ProofRef, reason
	route.UpdatedAt = store.Now()
	previous.HostServiceRoute = *route
	docs = append(docs, store.Doc{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Value: previous, Expected: &revision},
		store.Doc{Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, Value: resource, Expected: &closureRevision})
	if route.State == "closed" {
		// Publish port release and remove its retired relay from routing under
		// the same admission lock. A new route may reuse this device endpoint
		// only after the original carrier and relay retirement were proven.
		m.mu.Lock()
		defer m.mu.Unlock()
	}
	if err := m.db.Batch(ctx, docs, "device.route_updated", route.RouteID, map[string]any{"state": route.State, "operation": route.Operation}); err != nil {
		return err
	}
	if route.State == "closed" {
		delete(m.relays, route.RouteID)
	}
	return nil
}

func (m *Manager) Get(ctx context.Context, workspace, id string) (contracts.HostServiceRoute, error) {
	r, resource, _, _, err := m.load(ctx, workspace, id)
	if err == nil && r.State == "closed" {
		err = m.closed(ctx, r, resource)
	}
	return r.HostServiceRoute, err
}

func (m *Manager) closed(ctx context.Context, route record, resource contracts.ResourceClosure) error {
	if resource.Status != "closed" || resource.ProofRef != route.ProofRef || route.ProofRef == "" {
		return errors.New("DEVICE_ROUTE_CLOSURE_UNCONFIRMED")
	}
	return m.relayRetired(ctx, route)
}

func (m *Manager) List(ctx context.Context, workspace string) ([]contracts.HostServiceRoute, error) {
	rows, err := m.db.List(ctx, "host_service_route", workspace)
	if err != nil {
		return nil, err
	}
	routes := []contracts.HostServiceRoute{}
	for _, raw := range rows {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.State == "closed" {
			if _, err := m.Get(ctx, r.WorkspaceID, r.RouteID); err != nil {
				return nil, err
			}
		}
		routes = append(routes, r.HostServiceRoute)
	}
	return routes, nil
}

// remoteRoutePending is produced only after the adapter's unresolved outcome
// has been retained. It never covers a failed receipt or local producer close.
type remoteRoutePending struct{ cause error }

func (e *remoteRoutePending) Error() string { return e.cause.Error() }
func (e *remoteRoutePending) Unwrap() error { return e.cause }

func (m *Manager) Close(ctx context.Context, workspace, id string) (contracts.HostServiceRoute, error) {
	route, err := m.closeRoute(ctx, workspace, id)
	if pending, ok := err.(*remoteRoutePending); ok {
		err = pending.cause
	}
	return route, err
}

func (m *Manager) closeRoute(ctx context.Context, workspace, id string) (contracts.HostServiceRoute, error) {
	unlock, err := m.lock(ctx, id)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	defer unlock()
	r, resource, routeRevision, closureRevision, err := m.load(ctx, workspace, id)
	if err != nil {
		return r.HostServiceRoute, err
	}
	version := receiptVersion{routeRevision, closureRevision}
	route := r.HostServiceRoute
	if route.State == "closed" {
		return route, m.closed(ctx, r, resource)
	}
	adapter := m.adapters[route.Platform]
	if adapter == nil {
		return route, errors.New("DEVICE_ROUTE_ADAPTER_UNSUPPORTED")
	}
	var proof string
	remotePending := false
	// A new host, or a prior uncertain remove, may only inspect absence.
	readonly := route.StudioInstance != m.studio || route.Operation == "close"
	if readonly {
		proof, err = adapter.ConfirmHostRouteAbsent(ctx, r.carrierBinding())
		remotePending = err != nil || proof == ""
	} else if route.State != "ready" {
		if err = adapter.VerifyHostRoute(ctx, r.carrierBinding()); err != nil {
			proof, err = adapter.ConfirmHostRouteAbsent(ctx, r.carrierBinding())
			remotePending = err != nil || proof == ""
			readonly = true
		}
	}
	if !readonly && err == nil {
		if err := ctx.Err(); err != nil {
			return route, err
		}
		route.State, route.Operation, route.ErrorCode = "unresolved", "close", "DEVICE_ROUTE_CLOSE_UNCONFIRMED"
		if err := m.receipt(&route, r.PayloadHash, "unresolved", "close admitted; carrier outcome pending", version); err != nil {
			return route, err
		}
		version.route++
		version.closure++
		// Fence admission while holding the listener's port. Its exact reverse
		// mapping must be absent before the OS can give the port to a new owner.
		if err = m.fenceRelay(ctx, r); err == nil {
			proof, err = adapter.CloseHostRoute(ctx, r.carrierBinding())
			remotePending = err != nil || proof == ""
		}
	}
	if err == nil && proof != "" {
		// A replacement Engine has no live relay after its predecessor exits.
		// Retiring that durable receipt is safe only after the exact carrier is
		// absent, the old host port is unowned, and every attachment is retired.
		// Direct routes own only an address descriptor and have no relay.
		if r.RelayID != "" {
			err = m.retireRelayAfterAbsence(ctx, r, proof)
		}
	}
	if err != nil || proof == "" {
		var failure *Error
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_CLOSE_UNCONFIRMED"
		reason := "carrier mapping absence unconfirmed"
		if proof != "" {
			reason = "carrier mapping absent; local relay retirement unconfirmed"
		} else if !remotePending {
			reason = "local relay admission fence unconfirmed"
		}
		if errors.As(err, &failure) && failure.BeforeEffect && !readonly {
			route.Operation = "create"
			route.ErrorCode = "DEVICE_ROUTE_CLOSE_NOT_DISPATCHED"
			reason = "carrier close not dispatched"
		}
		receiptErr := m.receipt(&route, r.PayloadHash, "unresolved", reason, version)
		closeErr := errors.Join(errors.New(route.ErrorCode), err, receiptErr)
		if remotePending && receiptErr == nil && ctx.Err() == nil {
			return route, &remoteRoutePending{cause: closeErr}
		}
		return route, closeErr
	}
	route.State, route.Operation, route.ProofRef, route.ErrorCode = "closed", "close", proof, ""
	return route, m.receipt(&route, r.PayloadHash, "closed", "", version)
}

// Recovery never reissues carrier mutations and preserves the original owner.
// A leftover row belongs to a process that is gone, so a failed cleanup is
// logged for the next owner and startup continues.
func (m *Manager) Recover(ctx context.Context) error {
	rows, err := m.db.List(ctx, "host_service_route", "")
	if err != nil {
		slog.Warn("list device routes left by previous run", "error", err)
		return nil
	}
	for _, raw := range rows {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			slog.Warn("decode device route left by previous run", "error", err)
			continue
		}
		if r.State == "closed" {
			if _, err := m.Get(ctx, r.WorkspaceID, r.RouteID); err != nil {
				slog.Warn("read closed device route left by previous run", "routeId", r.RouteID, "error", err)
			}
			continue
		}
		if r.StudioInstance == m.studio {
			continue
		}
		_, _, rr, cr, err := m.load(ctx, r.WorkspaceID, r.RouteID)
		if err != nil {
			slog.Warn("load device route left by previous run", "routeId", r.RouteID, "error", err)
			continue
		}
		r.State, r.ErrorCode = "unresolved", "DEVICE_ROUTE_HOST_INTERRUPTED"
		if err := m.receipt(&r.HostServiceRoute, r.PayloadHash, "unresolved", "original Engine owner interrupted; read-only reconciliation required", receiptVersion{rr, cr}); err != nil {
			slog.Warn("mark device route left by previous run", "routeId", r.RouteID, "error", err)
		}
	}
	return nil
}

func (m *Manager) CloseOwned(ctx context.Context) error {
	m.mu.Lock()
	m.closing = true
	idle := m.createIdle
	m.mu.Unlock()
	var result error
	select {
	case <-idle:
	case <-ctx.Done():
		result = ctx.Err()
	}
	routes, err := m.List(ctx, "")
	failures := []error{result, err}
	for _, route := range routes {
		if route.StudioInstance != m.studio || route.State == "closed" {
			continue
		}
		if _, err := m.closeRoute(ctx, route.WorkspaceID, route.RouteID); err != nil {
			if pending, ok := err.(*remoteRoutePending); ok {
				slog.Warn("Device route cleanup remains pending", "routeId", route.RouteID, "error", pending.cause)
			} else {
				failures = append(failures, err)
			}
		}
	}
	// The in-memory producers still belong to this Engine when a route row,
	// adapter readback, or closure publication failed. Always stop and join them.
	m.mu.Lock()
	live := make([]*relay, 0, len(m.relays))
	for _, r := range m.relays {
		live = append(live, r)
	}
	m.mu.Unlock()
	for _, r := range live {
		unlock, err := m.lock(ctx, r.selection.Route.RouteID)
		if err != nil {
			failures = append(failures, err, r.forceStop(ctx))
			continue
		}
		// Remote absence and local producer retirement are independent facts.
		// Preserve the original owner's actual join even when the route must
		// remain unresolved until its carrier can be inspected again.
		failures = append(failures, m.retireOwnedRelay(ctx, r))
		unlock()
	}
	m.mu.Lock()
	creating := m.creating
	m.mu.Unlock()
	if creating != 0 {
		failures = append(failures, errors.New("DEVICE_ROUTE_CREATE_STILL_ACTIVE"))
	}
	for _, r := range live {
		failures = append(failures, r.checkStopped())
	}
	failures = append(failures, ctx.Err())
	return errors.Join(failures...)
}
