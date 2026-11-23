package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"
)

type Manager struct {
	db             *store.Store
	adapters       map[string]Adapter
	studio         string
	claim          Claim
	verifyListener VerifyListener
	locks          sync.Map
}

func New(db *store.Store, adapters map[string]Adapter, studio string, claim Claim, verify VerifyListener) *Manager {
	return &Manager{db: db, adapters: adapters, studio: studio, claim: claim, verifyListener: verify}
}

func (m *Manager) lock(session string) func() {
	value, _ := m.locks.LoadOrStore(session, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func localIP(ip net.IP) bool {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, address := range addresses {
		candidate, _, err := net.ParseCIDR(address.String())
		if err == nil && candidate.Equal(ip) {
			return true
		}
	}
	return false
}

// Preflight validates only the requested topology before a listener exists.
// An ephemeral port is not an endpoint; only Prepare may return one after bind.
func (m *Manager) Preflight(device contracts.Device, listenAddress, sourceAddress string, request Request) error {
	if err := contracts.Validate("ProxyRouteRequest", request); err != nil {
		return Reject("PROXY_ROUTE_REQUEST_INVALID")
	}
	if device.DeviceID == "" || device.PlatformIdentityRef == "" || device.DebugTarget == "" {
		return Reject("PROXY_ROUTE_OWNER_REQUIRED")
	}
	if m.adapters[device.Platform] == nil {
		return Reject("PROXY_ROUTE_ADAPTER_UNSUPPORTED")
	}
	if net.ParseIP(sourceAddress) == nil {
		return Reject("PROXY_ROUTE_SOURCE_ADDRESS_REQUIRED")
	}
	_, err := checkedRouteAddress(contracts.NetworkSession{Address: listenAddress, SourceAddress: sourceAddress}, device, request, true)
	return err
}

func routeAddress(session contracts.NetworkSession, device contracts.Device, request Request) (string, error) {
	return checkedRouteAddress(session, device, request, false)
}

func checkedRouteAddress(session contracts.NetworkSession, device contracts.Device, request Request, unbound bool) (string, error) {
	host, rawPort, err := net.SplitHostPort(session.Address)
	port, portErr := strconv.Atoi(rawPort)
	bindIP := net.ParseIP(host)
	if err != nil || portErr != nil || port < 0 || !unbound && port < 1 || port > 65535 || bindIP == nil {
		return "", Reject("PROXY_ROUTE_LISTENER_ADDRESS_REQUIRED")
	}
	if request.Kind == "reverse" {
		if request.AdvertiseHost != "" || request.DevicePort < 1024 || request.DevicePort > 65535 || host != "127.0.0.1" || session.SourceAddress != "127.0.0.1" || device.Platform != "android" && device.Platform != "harmony" {
			return "", Reject("PROXY_REVERSE_EXPLICIT_LOOPBACK_PORTS_REQUIRED")
		}
		return net.JoinHostPort("127.0.0.1", strconv.FormatInt(request.DevicePort, 10)), nil
	}
	if request.Kind != "direct" || request.DevicePort != 0 {
		return "", Reject("PROXY_ROUTE_KIND_INVALID")
	}
	advertised := bindIP
	if request.AdvertiseHost != "" {
		advertised = net.ParseIP(request.AdvertiseHost)
		if advertised == nil || !bindIP.IsUnspecified() && !bindIP.Equal(advertised) {
			return "", Reject("PROXY_ROUTE_ADVERTISE_BIND_MISMATCH")
		}
	}
	if advertised == nil || advertised.IsUnspecified() || advertised.IsMulticast() || !localIP(advertised) {
		return "", Reject("PROXY_ROUTE_EXPLICIT_LOCAL_ADVERTISE_HOST_REQUIRED")
	}
	if device.Platform == "ios" {
		if device.Kind == "simulator" && !advertised.IsLoopback() || device.Kind == "physical" && advertised.IsLoopback() || device.Kind != "simulator" && device.Kind != "physical" {
			return "", Reject("IOS_PROXY_ROUTE_RUNTIME_ADDRESS_MISMATCH")
		}
	} else if advertised.IsLoopback() {
		// Device-side loopback always requires an explicit reverse route.
		return "", Reject("PROXY_ROUTE_REVERSE_REQUIRED_FOR_DEVICE_LOOPBACK")
	}
	return net.JoinHostPort(advertised.String(), rawPort), nil
}

func (m *Manager) Prepare(ctx context.Context, session contracts.NetworkSession, device contracts.Device, request Request) (Route, error) {
	return m.prepare(ctx, session, device, request, nil, nil)
}

// PrepareEndpoint preserves the borrowed manual route. The child route and its
// closure belong to one immutable attempt endpoint, never the next borrower.
func (m *Manager) PrepareEndpoint(ctx context.Context, session contracts.NetworkSession, device contracts.Device, endpoint contracts.NetworkAttemptEndpoint) (Route, error) {
	request := Request{Kind: endpoint.Kind}
	host, port, err := net.SplitHostPort(endpoint.ProxyAddress)
	if err != nil {
		return Route{}, Reject("PROXY_ENDPOINT_ADDRESS_INVALID")
	}
	if endpoint.Kind == "reverse" {
		request.DevicePort, err = strconv.ParseInt(port, 10, 64)
	} else {
		request.AdvertiseHost = host
	}
	if err != nil {
		return Route{}, Reject("PROXY_ENDPOINT_ADDRESS_INVALID")
	}
	return m.prepare(ctx, session, device, request, &endpoint, nil)
}

func (m *Manager) OccupiedPorts(ctx context.Context, route Route) (map[int]bool, error) {
	if route.Kind == "direct" {
		return nil, nil
	}
	adapter, ok := m.adapters[route.Platform].(ReverseAdapter)
	if !ok {
		return nil, errors.New("PROXY_REVERSE_PORT_INVENTORY_UNAVAILABLE")
	}
	return adapter.ProxyPorts(ctx, Device(route))
}

func (m *Manager) prepare(ctx context.Context, session contracts.NetworkSession, device contracts.Device, request Request, endpoint *contracts.NetworkAttemptEndpoint, carrier *contracts.NetworkCaptureCarrier) (Route, error) {
	unlock := m.lock(session.SessionID)
	defer unlock()
	if m.claim == nil || m.verifyListener == nil || m.studio == "" || session.SessionID == "" || session.WorkspaceID == "" || session.DeviceID != device.DeviceID || device.PlatformIdentityRef == "" || device.DebugTarget == "" {
		return Route{}, Reject("PROXY_ROUTE_OWNER_REQUIRED")
	}
	// A Session-level route is prepared by an active manual Session, or by a
	// borrowed Session rebinding between attempts (Netplane's claim re-proves
	// the exact Run owner and that no attempt endpoint is live).
	rebindingRun := session.State == "paused" && session.Owner.Kind == "run" && session.Owner.RunID != "" && session.Capture.Facts.RebindState == "verifying"
	if carrier == nil && endpoint == nil && session.State != "active" && !rebindingRun || endpoint != nil && (session.State != "paused" || session.Owner.Kind != "run" || session.Owner.RunID != endpoint.RunID || endpoint.AttemptID == "" || endpoint.EndpointID == "" || endpoint.State != "planned" || endpoint.SessionID != session.SessionID || endpoint.WorkspaceID != session.WorkspaceID || endpoint.DeviceID != device.DeviceID || endpoint.PlatformIdentityRef != device.PlatformIdentityRef) {
		return Route{}, Reject("PROXY_ROUTE_SESSION_NOT_AVAILABLE")
	}
	if carrier != nil && (carrier.Owner.NetworkSessionID != session.SessionID || carrier.WorkspaceID != session.WorkspaceID || carrier.Owner.DeviceID != device.DeviceID || carrier.PlatformIdentityRef != device.PlatformIdentityRef || carrier.State != "planned" || carrier.AttemptID != "" && (session.Owner.Kind != "run" || session.Owner.RunID != carrier.RunID) || carrier.AttemptID == "" && session.Owner.Kind != "manual") {
		return Route{}, Reject("PROXY_CARRIER_OWNER_CHANGED")
	}
	transportSession := session
	if carrier != nil {
		transportSession.Address = carrier.HostAddress
	}
	if endpoint != nil {
		transportSession.Address = endpoint.HostAddress
	}
	proxy, err := routeAddress(transportSession, device, request)
	if err != nil {
		return Route{}, err
	}
	adapter := m.adapters[device.Platform]
	if adapter == nil {
		return Route{}, Reject("PROXY_ROUTE_ADAPTER_UNSUPPORTED")
	}
	metadata, err := adapter.PlanProxyRoute(ctx, device, transportSession.Address, request.DevicePort)
	if err != nil {
		return Route{}, err
	}
	now, id := store.Now(), store.ID("route")
	route := Route{RouteID: id, WorkspaceID: session.WorkspaceID, SessionID: session.SessionID, DeviceID: device.DeviceID, Platform: device.Platform,
		RuntimeKind: device.Kind, PlatformIdentityRef: device.PlatformIdentityRef, DebugTarget: device.DebugTarget, BootIdentity: device.BootIdentity, ConnectionGeneration: device.ConnectionGeneration,
		Kind: request.Kind, State: "planned", HostAddress: transportSession.Address, ProxyAddress: proxy, ResourceID: id + ":route", StudioInstance: m.studio, Metadata: metadata, CreatedAt: now, UpdatedAt: now}
	if endpoint != nil {
		route.EndpointID, route.RunID, route.AttemptID = endpoint.EndpointID, endpoint.RunID, endpoint.AttemptID
	}
	if carrier != nil {
		route.CarrierID, route.RunID, route.AttemptID = carrier.CarrierID, carrier.RunID, carrier.AttemptID
	}
	if route.Metadata == nil {
		route.Metadata = map[string]string{}
	}
	if err := contracts.Validate("ProxyRoute", route); err != nil {
		return Route{}, Reject("PROXY_ROUTE_PLAN_INVALID")
	}
	resource := contracts.ResourceClosure{ResourceID: route.ResourceID, Kind: "proxy_route", OwnerScope: "manual", OwnerID: session.SessionID, DeviceID: device.DeviceID, Critical: true, RequiredForVerdict: false, Status: "pending", Metadata: map[string]any{"routeId": id, "sessionId": session.SessionID, "direction": request.Kind}}
	if endpoint != nil {
		resource.OwnerScope, resource.OwnerID, resource.RequiredForVerdict = "attempt", endpoint.AttemptID, true
	}
	if carrier != nil {
		resource.OwnerScope = "network_session"
		if carrier.AttemptID != "" {
			resource.OwnerScope, resource.OwnerID, resource.RequiredForVerdict = "attempt", carrier.AttemptID, true
		}
	}
	if err := m.claim(ctx, session, route, resource); err != nil {
		return route, store.DeviceRoutePortError(err)
	}
	if err := m.verifyListener(ctx, route.WorkspaceID, route.SessionID, route.DeviceID, route.HostAddress); err != nil {
		route.State, route.ErrorCode, route.ProofRef = "closed", "PROXY_ROUTE_LISTENER_UNAVAILABLE", "proxy-route-not-dispatched:"+id
		resource.Status, resource.ProofRef = "closed", route.ProofRef
		return route, errors.Join(Reject(route.ErrorCode), m.receipt(&route, resource))
	}
	proof, err := adapter.OpenProxyRoute(ctx, route)
	if err != nil {
		var rejected *Error
		if errors.As(err, &rejected) && rejected.BeforeEffect {
			route.State, resource.Status = "closed", "closed"
			route.ErrorCode, resource.ProofRef = rejected.Code, "proxy-route-not-dispatched:"+id
			route.ProofRef = resource.ProofRef
		} else {
			route.State, resource.Status = "unresolved", "unresolved"
			route.ErrorCode, resource.Reason = "PROXY_ROUTE_OPEN_UNCONFIRMED", "proxy route dispatch or readback unconfirmed"
		}
		return route, errors.Join(err, m.receipt(&route, resource))
	}
	if proof == "" {
		route.State, resource.Status = "unresolved", "unresolved"
		route.ErrorCode, resource.Reason = "PROXY_ROUTE_OPEN_UNCONFIRMED", "proxy route receipt missing"
		return route, errors.Join(errors.New(route.ErrorCode), m.receipt(&route, resource))
	}
	if err := m.verifyListener(ctx, route.WorkspaceID, route.SessionID, route.DeviceID, route.HostAddress); err != nil {
		route.State, route.ErrorCode = "unresolved", "PROXY_ROUTE_LISTENER_LOST_DURING_PREPARATION"
		resource.Status, resource.Reason = "unresolved", "owned proxy listener lost while route dispatch completed"
		return route, errors.Join(errors.New(route.ErrorCode), m.receipt(&route, resource))
	}
	route.State, route.ProofRef, resource.ProofRef = "ready", proof, proof
	if err := m.receipt(&route, resource); err != nil {
		route.State, route.ErrorCode = "unresolved", "PROXY_ROUTE_READY_NOT_PUBLISHED"
		resource.Status, resource.Reason = "unresolved", "route dispatch completed but current session ownership was not published"
		return route, errors.Join(err, m.receipt(&route, resource))
	}
	return route, nil
}

func (m *Manager) receipt(route *Route, resource contracts.ResourceClosure) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var previous Route
	routeRevision, err := m.db.GetInWorkspace(ctx, "proxy_route", route.RouteID, route.WorkspaceID, &previous)
	if err != nil || previous.SessionID != route.SessionID || previous.ResourceID != route.ResourceID || previous.State == "closed" && route.State != "closed" {
		return errors.New("PROXY_ROUTE_RECEIPT_OWNER_CHANGED")
	}
	var previousResource contracts.ResourceClosure
	resourceRevision, err := m.db.GetInWorkspace(ctx, "closure", resource.ResourceID, route.WorkspaceID, &previousResource)
	if err != nil || !OwnsResource(*route, previousResource) {
		return errors.New("PROXY_ROUTE_RESOURCE_OWNER_MISMATCH")
	}
	docs := []store.Doc{}
	if route.State == "ready" {
		ownerDocs, _, err := m.ownerDocuments(ctx, *route)
		if err != nil {
			return err
		}
		docs = append(docs, ownerDocs...)
	}
	route.UpdatedAt = store.Now()
	docs = append(docs, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: route.WorkspaceID, Value: *route, Expected: &routeRevision}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: route.WorkspaceID, Value: resource, Expected: &resourceRevision})
	return m.db.Batch(ctx, docs, "network.route_updated", route.RouteID, map[string]any{"state": route.State})
}

func (m *Manager) Get(ctx context.Context, workspace, id string) (Route, error) {
	var route Route
	_, err := m.db.GetInWorkspace(ctx, "proxy_route", id, workspace, &route)
	return route, err
}

func (m *Manager) Close(ctx context.Context, workspace, id string) (Route, error) {
	route, err := m.Get(ctx, workspace, id)
	if err != nil {
		return route, err
	}
	unlock := m.lock(route.SessionID)
	defer unlock()
	lockedSession := route.SessionID
	routeRevision, err := m.db.GetInWorkspace(ctx, "proxy_route", id, workspace, &route)
	if err != nil {
		return route, err
	}
	if route.RouteID != id || route.WorkspaceID != workspace || route.SessionID != lockedSession {
		return route, errors.New("PROXY_ROUTE_RECEIPT_OWNER_CHANGED")
	}
	var resource contracts.ResourceClosure
	resourceRevision, err := m.db.GetInWorkspace(ctx, "closure", route.ResourceID, workspace, &resource)
	if err != nil || !OwnsResource(route, resource) {
		return route, errors.New("PROXY_ROUTE_RESOURCE_OWNER_MISMATCH")
	}
	if route.State == "closed" {
		if route.ProofRef == "" || resource.Status != "closed" || resource.ProofRef != route.ProofRef {
			return route, errors.New("PROXY_ROUTE_CLOSURE_UNCONFIRMED")
		}
		return route, nil
	}
	adapter := m.adapters[route.Platform]
	if adapter == nil {
		return route, errors.New("PROXY_ROUTE_ADAPTER_UNSUPPORTED")
	}
	if contracts.Validate("ProxyRoute", route) != nil || resource.Metadata["routeId"] != route.RouteID || resource.Metadata["sessionId"] != route.SessionID || resource.Metadata["direction"] != route.Kind {
		return route, errors.New("PROXY_ROUTE_RESOURCE_OWNER_MISMATCH")
	}
	// An explicitly unknown prior close remains read-only. A fresh intent does
	// not turn that operation's missing result into permission to remove again.
	readOnly := route.CloseIntent.State == "dispatched" || route.ErrorCode == "PROXY_ROUTE_CLOSE_UNCONFIRMED"
	if route.CloseIntent.State == "completed" {
		return route, errors.New("PROXY_ROUTE_CLOSURE_UNCONFIRMED")
	}
	if !readOnly && route.CloseIntent.RequestID == "" {
		next := route
		next.CloseIntent = contracts.ProxyRouteCloseIntent{RequestID: store.ID("route_close"), State: "planned", CreatedAt: store.Now()}
		next.UpdatedAt = store.Now()
		docs := closeOwnerDocuments(route)
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &resourceRevision, ReadOnly: true},
			store.Doc{Kind: "proxy_route", ID: id, Workspace: workspace, Value: next, Expected: &routeRevision})
		if err = m.db.Batch(ctx, docs, "network.route_close_planned", id, map[string]any{"requestId": next.CloseIntent.RequestID}); err != nil {
			return route, err
		}
		route, routeRevision = next, routeRevision+1
	}
	// Keep the revisions from before I/O (including our own intent transition).
	// A late result cannot inherit a concurrent replacement owner's revision.
	persist := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		route.UpdatedAt = store.Now()
		docs := closeOwnerDocuments(route)
		docs = append(docs,
			store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: workspace, Value: route, Expected: &routeRevision},
			store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, Expected: &resourceRevision},
		)
		return m.db.Batch(ctx, docs, "network.route_updated", route.RouteID, map[string]any{"state": route.State, "closeIntent": route.CloseIntent})
	}
	beforeDispatch := func(device contracts.Device) func() error {
		return func() error {
			if route.CloseIntent.State != "planned" {
				return errors.New("PROXY_ROUTE_CLOSE_ALREADY_DISPATCHED")
			}
			next := route
			next.CloseIntent.State, next.CloseIntent.DispatchedAt, next.UpdatedAt = "dispatched", store.Now(), store.Now()
			docs := closeOwnerDocuments(route)
			docs = append(docs, store.Doc{Kind: "device", ID: route.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
				var current contracts.Device
				if contracts.DecodeJSON(raw, &current) != nil || !closeDeviceMatches(route, current) || current.BootIdentity != device.BootIdentity || current.PreparationID != device.PreparationID || current.ConnectionGeneration != device.ConnectionGeneration {
					return errors.New("PROXY_ROUTE_DEVICE_CHANGED")
				}
				return nil
			}}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &resourceRevision, ReadOnly: true},
				store.Doc{Kind: "proxy_route", ID: id, Workspace: workspace, Value: next, Expected: &routeRevision})
			if err := m.db.Batch(ctx, docs, "network.route_close_dispatched", id, map[string]any{"requestId": next.CloseIntent.RequestID}); err != nil {
				return err
			}
			route, routeRevision = next, routeRevision+1
			return nil
		}
	}
	proof := ""
	if readOnly {
		proof, err = adapter.ConfirmProxyRouteAbsent(ctx, route)
	} else {
		var device contracts.Device
		var observationErr error
		if route.Kind == "reverse" {
			_, observationErr = m.db.Get(ctx, "device", route.DeviceID, &device)
			if observationErr == nil && !closeDeviceMatches(route, device) {
				observationErr = Reject("PROXY_ROUTE_DEVICE_CHANGED")
			}
		}
		if observationErr != nil {
			// Lack of an original-boot controller prohibits removal. The exact
			// original mapping may nevertheless already be absent.
			proof, err = adapter.ConfirmProxyRouteAbsent(ctx, route)
			if err != nil {
				err = errors.Join(observationErr, err)
			}
		} else {
			proof, err = adapter.CloseProxyRoute(ctx, route, device, beforeDispatch(device))
		}
	}
	if err != nil || proof == "" {
		route.State, route.ErrorCode = "unresolved", "PROXY_ROUTE_CLOSE_UNCONFIRMED"
		if route.CloseIntent.State == "planned" {
			route.ErrorCode = "PROXY_ROUTE_CLOSE_NOT_DISPATCHED"
		}
		resource.Status, resource.Reason = "unresolved", "proxy route closure or ownership unconfirmed"
		return route, errors.Join(err, errors.New(route.ErrorCode), persist())
	}
	route.State, route.ProofRef, route.ErrorCode = "closed", proof, ""
	if route.CloseIntent.RequestID != "" {
		route.CloseIntent.State = "completed"
	}
	resource.Status, resource.ProofRef, resource.Reason = "closed", proof, ""
	return route, persist()
}

func (m *Manager) GetReady(ctx context.Context, workspace, routeID, deviceID string) (Route, error) {
	var route Route
	routeRevision, err := m.db.GetInWorkspace(ctx, "proxy_route", routeID, workspace, &route)
	if err != nil || route.State != "ready" || route.DeviceID != deviceID || route.ProofRef == "" {
		return Route{}, errors.New("PROXY_ROUTE_NOT_READY")
	}
	unlock := m.lock(route.SessionID)
	defer unlock()
	if routeRevision, err = m.db.GetInWorkspace(ctx, "proxy_route", routeID, workspace, &route); err != nil || route.State != "ready" || route.DeviceID != deviceID || route.ProofRef == "" {
		return Route{}, errors.New("PROXY_ROUTE_NOT_READY")
	}
	ownerDocs, session, err := m.ownerDocuments(ctx, route)
	if err != nil {
		return Route{}, err
	}
	var resource contracts.ResourceClosure
	resourceRevision, err := m.db.GetInWorkspace(ctx, "closure", route.ResourceID, workspace, &resource)
	if err != nil || resource.Status != "pending" || !OwnsResource(route, resource) || resource.ProofRef != route.ProofRef {
		return Route{}, errors.New("PROXY_ROUTE_RESOURCE_CHANGED")
	}
	if m.verifyListener == nil {
		return Route{}, errors.New("PROXY_ROUTE_LISTENER_UNAVAILABLE")
	}
	if err := m.verifyListener(ctx, workspace, session.SessionID, deviceID, route.HostAddress); err != nil {
		return Route{}, &Error{Code: "PROXY_ROUTE_LISTENER_UNAVAILABLE", Cause: err}
	}
	if route.Kind == "direct" {
		host, _, err := net.SplitHostPort(route.ProxyAddress)
		if err != nil {
			return Route{}, errors.New("PROXY_ROUTE_ADVERTISE_CHANGED")
		}
		address, err := routeAddress(session, Device(route), Request{Kind: "direct", AdvertiseHost: host})
		if err != nil || address != route.ProxyAddress {
			return Route{}, errors.New("PROXY_ROUTE_ADVERTISE_CHANGED")
		}
	}
	adapter := m.adapters[route.Platform]
	if adapter == nil {
		return Route{}, errors.New("PROXY_ROUTE_CARRIER_UNCONFIRMED")
	}
	if err := adapter.VerifyProxyRoute(ctx, route); err != nil {
		return Route{}, &Error{Code: "PROXY_ROUTE_CARRIER_UNCONFIRMED", Cause: err}
	}
	ownerDocs = append(ownerDocs, store.Doc{Kind: "proxy_route", ID: routeID, Workspace: workspace, Expected: &routeRevision, ReadOnly: true}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &resourceRevision, ReadOnly: true})
	if err := m.db.Batch(ctx, ownerDocs, "", "", nil); err != nil {
		return Route{}, &Error{Code: "PROXY_ROUTE_PUBLICATION_CHANGED", Cause: err}
	}
	return route, nil
}

func (m *Manager) PrepareCarrier(ctx context.Context, session contracts.NetworkSession, device contracts.Device, carrier contracts.NetworkCaptureCarrier) (Route, error) {
	request := Request{Kind: carrier.Kind}
	host, port, err := net.SplitHostPort(carrier.DeviceAddress)
	if err != nil {
		return Route{}, Reject("PROXY_CARRIER_ADDRESS_INVALID")
	}
	if carrier.Kind == "reverse" {
		request.DevicePort, err = strconv.ParseInt(port, 10, 64)
	} else {
		request.AdvertiseHost = host
	}
	if err != nil {
		return Route{}, Reject("PROXY_CARRIER_ADDRESS_INVALID")
	}
	return m.prepare(ctx, session, device, request, nil, &carrier)
}
