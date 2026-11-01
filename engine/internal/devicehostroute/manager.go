package devicehostroute

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	PayloadHash string `json:"payloadHash"`
}

type receiptVersion struct{ route, closure int64 }

type Manager struct {
	db       *store.Store
	adapters map[string]Adapter
	studio   string
	locks    sync.Map
}

func New(db *store.Store, adapters map[string]Adapter, studio string) (*Manager, error) {
	if db == nil || studio == "" {
		return nil, errors.New("DEVICE_ROUTE_OWNER_REQUIRED")
	}
	if err := db.EnsureDeviceRoutePortIndex(context.Background()); err != nil {
		return nil, err
	}
	return &Manager{db: db, adapters: adapters, studio: studio}, nil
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

func addresses(device contracts.Device, request Request) (string, string, string, error) {
	u, err := url.Parse(request.HostOrigin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", "", "", Reject("DEVICE_ROUTE_ORIGIN_INVALID")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || !localAddress(ip) {
		return "", "", "", Reject("DEVICE_ROUTE_EXPLICIT_LOCAL_IP_REQUIRED")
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
		return "", "", "", Reject("DEVICE_ROUTE_PORT_INVALID")
	}
	host := net.JoinHostPort(ip.String(), port)
	if device.Platform == "android" || device.Platform == "harmony" {
		if request.Kind != "reverse" || u.Hostname() != "127.0.0.1" || request.DevicePort < 1025 || request.DevicePort > 65535 {
			return "", "", "", Reject("DEVICE_ROUTE_REVERSE_LOOPBACK_REQUIRED")
		}
		deviceAddress := net.JoinHostPort("127.0.0.1", strconv.FormatInt(request.DevicePort, 10))
		u.Host = deviceAddress
		return host, deviceAddress, u.String(), nil
	}
	if device.Platform != "ios" || request.Kind != "direct" || request.DevicePort != 0 ||
		device.Kind == "simulator" && !ip.IsLoopback() || device.Kind == "physical" && ip.IsLoopback() || device.Kind != "simulator" && device.Kind != "physical" {
		return "", "", "", Reject("DEVICE_ROUTE_RUNTIME_ADDRESS_MISMATCH")
	}
	return host, host, request.HostOrigin, nil
}

// The host socket (and HTTPS trust) is checked. This cannot prove a phone has
// connected; direct routes create only a scoped, validated address descriptor.
func verifyHost(ctx context.Context, origin, address string) error {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	u, err := url.Parse(origin)
	if err != nil {
		return err
	}
	var connection net.Conn
	if u.Scheme == "https" {
		connection, err = (&tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: u.Hostname()}}).DialContext(ctx, "tcp", address)
	} else {
		connection, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return &Error{Code: "DEVICE_ROUTE_HOST_UNAVAILABLE", BeforeEffect: true, Cause: err}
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

func (m *Manager) Create(ctx context.Context, workspace string, request Request) (contracts.HostServiceRoute, error) {
	if err := contracts.Validate("method:device.route.create", request); err != nil {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_REQUEST_INVALID")
	}
	unlock, err := m.lock(ctx, request.RouteID)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	defer unlock()
	var ws contracts.Workspace
	wsRevision, err := m.db.Get(ctx, "workspace", workspace, &ws)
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
		return previous.HostServiceRoute, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return contracts.HostServiceRoute{}, err
	}
	if err := m.db.DispatchError(); err != nil {
		return contracts.HostServiceRoute{}, err
	}
	var device contracts.Device
	deviceRevision, err := m.db.Get(ctx, "device", request.DeviceID, &device)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if device.DeviceID != request.DeviceID || device.PlatformIdentityRef == "" || device.DebugTarget == "" {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_DEVICE_IDENTITY_REQUIRED")
	}
	host, destination, origin, err := addresses(device, request)
	if err != nil {
		return contracts.HostServiceRoute{}, err
	}
	adapter := m.adapters[device.Platform]
	if adapter == nil {
		return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_ADAPTER_UNSUPPORTED")
	}
	if err := verifyHost(ctx, request.HostOrigin, host); err != nil {
		return contracts.HostServiceRoute{}, err
	}
	if request.Kind == "reverse" {
		reverse, ok := adapter.(ReverseAdapter)
		if !ok {
			return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_PORT_INVENTORY_UNAVAILABLE")
		}
		ports, err := reverse.HostRoutePorts(ctx, device)
		if err != nil {
			return contracts.HostServiceRoute{}, err
		}
		if ports[int(request.DevicePort)] {
			return contracts.HostServiceRoute{}, Reject("DEVICE_ROUTE_PORT_BUSY")
		}
	}
	metadata, err := adapter.PlanHostRoute(ctx, device, host, request.DevicePort)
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
	err = m.db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true},
		{Kind: "device", ID: device.DeviceID, Expected: &deviceRevision, ReadOnly: true},
		{Kind: "host_service_route", ID: route.RouteID, Workspace: workspace, Value: stored, CreateOnly: true},
		{Kind: "closure", ID: route.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true}}, "device.route_planned", route.RouteID, nil)
	if err != nil {
		return route, store.DeviceRoutePortError(err)
	}
	if err := ctx.Err(); err != nil {
		route.State, route.ErrorCode, route.ProofRef = "closed", "DEVICE_ROUTE_NOT_DISPATCHED", "host-route-not-dispatched:"+route.RouteID
		return route, errors.Join(err, m.receipt(&route, payload, "closed", "", receiptVersion{1, 1}))
	}
	proof, err := adapter.OpenHostRoute(ctx, binding(route))
	if err != nil {
		var failure *Error
		if errors.As(err, &failure) && failure.BeforeEffect {
			route.State, route.ErrorCode, route.ProofRef = "closed", failure.Code, "host-route-not-dispatched:"+route.RouteID
			return route, errors.Join(err, m.receipt(&route, payload, "closed", "", receiptVersion{1, 1}))
		}
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_CREATE_UNCONFIRMED"
		return route, errors.Join(errors.New(route.ErrorCode), err, m.receipt(&route, payload, "unresolved", "create dispatch or readback unconfirmed", receiptVersion{1, 1}))
	}
	if proof == "" {
		err = errors.New("DEVICE_ROUTE_CARRIER_RECEIPT_MISSING")
	} else {
		err = verifyHost(ctx, route.HostOrigin, route.HostAddress)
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
	docs := []store.Doc{}
	if route.State == "ready" {
		var ws contracts.Workspace
		var device contracts.Device
		wr, err := m.db.Get(ctx, "workspace", route.WorkspaceID, &ws)
		if err != nil || !authorized(ws, route.HostOrigin) {
			return errors.New("DEVICE_ROUTE_ORIGIN_NOT_AUTHORIZED")
		}
		dr, err := m.db.Get(ctx, "device", route.DeviceID, &device)
		if err != nil || device.PlatformIdentityRef != route.PlatformIdentityRef || device.DebugTarget != route.DebugTarget || device.BootIdentity != route.BootIdentity || device.ConnectionGeneration != route.ConnectionGeneration {
			return errors.New("DEVICE_ROUTE_DEVICE_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "workspace", ID: route.WorkspaceID, Workspace: route.WorkspaceID, Expected: &wr, ReadOnly: true}, store.Doc{Kind: "device", ID: route.DeviceID, Expected: &dr, ReadOnly: true})
	}
	resource.Status, resource.ProofRef, resource.Reason = status, route.ProofRef, reason
	route.UpdatedAt = store.Now()
	docs = append(docs, store.Doc{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Value: record{HostServiceRoute: *route, PayloadHash: payload}, Expected: &revision},
		store.Doc{Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, Value: resource, Expected: &closureRevision})
	return m.db.Batch(ctx, docs, "device.route_updated", route.RouteID, map[string]any{"state": route.State, "operation": route.Operation})
}

func (m *Manager) Get(ctx context.Context, workspace, id string) (contracts.HostServiceRoute, error) {
	r, resource, _, _, err := m.load(ctx, workspace, id)
	if err == nil && r.State == "closed" && (resource.Status != "closed" || resource.ProofRef != r.ProofRef || r.ProofRef == "") {
		err = errors.New("DEVICE_ROUTE_CLOSURE_UNCONFIRMED")
	}
	return r.HostServiceRoute, err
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
		routes = append(routes, r.HostServiceRoute)
	}
	return routes, nil
}

func (m *Manager) Close(ctx context.Context, workspace, id string) (contracts.HostServiceRoute, error) {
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
		if resource.Status != "closed" || resource.ProofRef != route.ProofRef || route.ProofRef == "" {
			return route, errors.New("DEVICE_ROUTE_CLOSURE_UNCONFIRMED")
		}
		return route, nil
	}
	adapter := m.adapters[route.Platform]
	if adapter == nil {
		return route, errors.New("DEVICE_ROUTE_ADAPTER_UNSUPPORTED")
	}
	var proof string
	// A new host, or a prior uncertain remove, may only inspect absence.
	readonly := route.StudioInstance != m.studio || route.Operation == "close"
	if readonly {
		proof, err = adapter.ConfirmHostRouteAbsent(ctx, binding(route))
	} else if route.State != "ready" {
		if err = adapter.VerifyHostRoute(ctx, binding(route)); err != nil {
			proof, err = adapter.ConfirmHostRouteAbsent(ctx, binding(route))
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
		proof, err = adapter.CloseHostRoute(ctx, binding(route))
	}
	if err != nil || proof == "" {
		var failure *Error
		route.State, route.ErrorCode = "unresolved", "DEVICE_ROUTE_CLOSE_UNCONFIRMED"
		if errors.As(err, &failure) && failure.BeforeEffect && !readonly {
			route.Operation = "create"
			route.ErrorCode = "DEVICE_ROUTE_CLOSE_NOT_DISPATCHED"
		}
		return route, errors.Join(errors.New(route.ErrorCode), err, m.receipt(&route, r.PayloadHash, "unresolved", "closure or exact carrier ownership unconfirmed", version))
	}
	route.State, route.Operation, route.ProofRef, route.ErrorCode = "closed", "close", proof, ""
	return route, m.receipt(&route, r.PayloadHash, "closed", "", version)
}

// Recovery never reissues carrier mutations and preserves the original owner.
func (m *Manager) Recover(ctx context.Context) error {
	rows, err := m.db.List(ctx, "host_service_route", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if r.State == "closed" || r.StudioInstance == m.studio {
			continue
		}
		_, _, rr, cr, err := m.load(ctx, r.WorkspaceID, r.RouteID)
		if err != nil {
			return err
		}
		r.State, r.ErrorCode = "unresolved", "DEVICE_ROUTE_HOST_INTERRUPTED"
		if err := m.receipt(&r.HostServiceRoute, r.PayloadHash, "unresolved", "original Engine owner interrupted; read-only reconciliation required", receiptVersion{rr, cr}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) CloseOwned(ctx context.Context) error {
	routes, err := m.List(ctx, "")
	if err != nil {
		return err
	}
	var failures []error
	for _, route := range routes {
		if route.StudioInstance != m.studio || route.State == "closed" {
			continue
		}
		if _, err := m.Close(ctx, route.WorkspaceID, route.RouteID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
