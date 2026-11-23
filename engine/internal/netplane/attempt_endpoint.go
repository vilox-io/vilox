package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"
)

type attemptEndpoint struct {
	info        contracts.NetworkAttemptEndpoint
	net         net.Listener
	server      *http.Server
	done        chan struct{}
	current     *runtimeBinding
	closing     bool
	closeResult *sessionClose
}

func bindingResource(b contracts.Binding) contracts.ResourceClosure {
	r := lifecycle.BindingResource(b)
	if b.AttemptID != "" {
		r.OwnerScope, r.OwnerID = "attempt", b.AttemptID
	}
	return r
}

func endpointResource(e contracts.NetworkAttemptEndpoint) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: e.EndpointID, Kind: "network_endpoint", OwnerScope: "attempt", OwnerID: e.AttemptID, DeviceID: e.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
}

// Historical reservations are released only by a durable managed-client
// retirement receipt. Closed sockets alone never make an address reusable.
func (n *Netplane) endpointReservations(ctx context.Context, run string) (map[string]bool, error) {
	rows, err := n.DB.ReservedNetworkEndpoints(ctx, run)
	if err != nil {
		return nil, err
	}
	reserved := map[string]bool{}
	for _, raw := range rows {
		var e contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &e); err != nil {
			return nil, err
		}
		_, port, err := net.SplitHostPort(e.HostAddress)
		if err != nil {
			return nil, err
		}
		reserved["host:"+port] = true
		if e.Kind == "reverse" {
			reserved[e.PlatformIdentityRef+":"+e.ProxyAddress] = true
		}
	}
	return reserved, nil
}

func (n *Netplane) ensureAttemptEndpoint(ctx context.Context, workspace, device, run, sessionID, attempt string, client contracts.NetworkEndpointClient) (*attemptEndpoint, error) {
	if n.Routes == nil {
		return nil, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !listenerLive(l) || l.session.WorkspaceID != workspace || l.session.SessionID != sessionID || l.session.DeviceID != device || l.session.State != "paused" || l.session.Owner.RunID != run {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_RUN_ADMISSION_CHANGED")
	}
	// No attempt is admitted while the borrowed Session is moving to a new
	// carrier; the next attempt starts only after the rebind is verified.
	if l.session.Capture.Facts.RebindState != "" {
		n.mu.Unlock()
		return nil, errors.New("DEVICE_CARRIER_REBINDING")
	}
	if existing := l.endpoints[attempt]; existing != nil {
		valid := !existing.closing && existing.info.RunID == run && existing.info.AppID == client.AppID && existing.info.DefinitionHash == client.DefinitionHash && existing.info.ClientGeneration == client.ClientGeneration && existing.info.State == "active"
		n.mu.Unlock()
		if !valid {
			return nil, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
		}
		return existing, nil
	}
	if len(l.endpoints) != 0 || l.current != nil {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
	}
	session := l.session
	n.mu.Unlock()
	route, err := n.Routes.GetReady(ctx, workspace, session.RouteID, device)
	if err != nil {
		return nil, err
	}
	routeDevice := proxyroute.Device(route)
	if route.Platform == "android" && session.Capture.Scope.Requested.Kind == "apps" {
		ctx, routeDevice, err = n.proveAndroidCaptureCarrier(ctx, session)
		if err != nil {
			return nil, err
		}
	}
	occupied, err := n.Routes.OccupiedPorts(ctx, route)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	if n.shuttingDown || !listenerLive(l) || n.listeners[sessionID] != l || !sameSession(l.session, session) || len(l.endpoints) != 0 || l.current != nil {
		n.mu.Unlock()
		return nil, errors.New("NETWORK_RUN_ADMISSION_CHANGED")
	}
	defer n.mu.Unlock()
	admission, err := n.DB.EndpointAdmission(ctx, attempt, device, run)
	if err != nil {
		return nil, err
	}
	if admission.AttemptExists {
		return nil, errors.New("NETWORK_ENDPOINT_ATTEMPT_RETIRED")
	}
	if admission.DeviceUnretired {
		return nil, errors.New("NETWORK_PREVIOUS_CLIENT_NOT_RETIRED")
	}
	reserved, err := n.endpointReservations(ctx, run)
	if err != nil {
		return nil, err
	}
	if route.Kind == "reverse" {
		addresses, err := n.DB.ReservedDeviceReverseAddresses(ctx, route.PlatformIdentityRef)
		if err != nil {
			return nil, err
		}
		for _, address := range addresses {
			reserved[route.PlatformIdentityRef+":"+address] = true
		}
	}
	host, _, err := net.SplitHostPort(session.Address)
	if err != nil {
		return nil, err
	}
	advertised, _, err := net.SplitHostPort(route.ProxyAddress)
	if err != nil {
		return nil, err
	}
	var ln net.Listener
	proxy := ""
	// A bounded deterministic allocation scans available addresses before Serve
	// or carrier mutation. An unresolved reservation is never bypassed by chance.
	for port := 49152; port <= 65535; port++ {
		p := strconv.Itoa(port)
		candidate := net.JoinHostPort(advertised, p)
		if occupied[port] || reserved["host:"+p] || route.Kind == "reverse" && reserved[route.PlatformIdentityRef+":"+candidate] || candidate == route.ProxyAddress {
			continue
		}
		ln, err = listenAttemptEndpoint(ctx, net.JoinHostPort(host, p))
		if err == nil {
			proxy = candidate
			break
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}
	}
	if ln == nil {
		return nil, errors.New("NETWORK_ENDPOINT_PORT_SPACE_EXHAUSTED")
	}
	e := &attemptEndpoint{info: contracts.NetworkAttemptEndpoint{EndpointID: store.ID("endpoint"), WorkspaceID: workspace, SessionID: sessionID, DeviceID: device, RunID: run, AttemptID: attempt, PlatformIdentityRef: route.PlatformIdentityRef, Kind: route.Kind, HostAddress: ln.Addr().String(), ProxyAddress: proxy, AppID: client.AppID, DefinitionHash: client.DefinitionHash, ClientGeneration: client.ClientGeneration, State: "planned", RetirementStatus: "reserved", CreatedAt: store.Now()}, net: ln, done: make(chan struct{})}
	resource := endpointResource(e.info)
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_endpoint", ID: e.info.EndpointID, Workspace: workspace, Value: e.info, CreateOnly: true}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true}}, "network.endpoint_planned", e.info.EndpointID, nil); err != nil {
		ln.Close()
		return nil, err
	}
	e.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.handle(l, w, r) }), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, boundKey{}, c.(*boundConn))
	}, ConnState: func(c net.Conn, state http.ConnState) { c.(*boundConn).connectionState(state) }}
	l.endpoints[attempt] = e
	go func() { defer close(e.done); _ = e.server.Serve(&boundListener{Listener: ln, n: n, l: l, endpoint: e}) }()
	// Route preparation calls back into the listener owner and cannot hold mu.
	endpointSnapshot := e.info
	n.mu.Unlock()
	prepared, prepareErr := n.Routes.PrepareEndpoint(ctx, session, routeDevice, endpointSnapshot)
	n.mu.Lock()
	if prepareErr != nil {
		return e, prepareErr
	}
	if e.closing || l.endpoints[attempt] != e || e.info.RouteID != prepared.RouteID {
		return e, errors.New("NETWORK_ENDPOINT_ROUTE_CHANGED")
	}
	return e, nil
}

func (n *Netplane) claimEndpointRoute(ctx context.Context, expected Session, route contracts.ProxyRoute, closure contracts.ResourceClosure) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[expected.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, expected) || expected.State != "paused" || expected.Owner.RunID != route.RunID {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	e := l.endpoints[route.AttemptID]
	if e == nil || e.closing || e.info.EndpointID != route.EndpointID || e.info.State != "planned" || e.info.RouteID != "" || e.info.HostAddress != route.HostAddress || e.info.ProxyAddress != route.ProxyAddress || e.info.PlatformIdentityRef != route.PlatformIdentityRef || route.SessionID != expected.SessionID || route.WorkspaceID != expected.WorkspaceID || route.DeviceID != expected.DeviceID || route.State != "planned" || route.RouteID == "" || closure.ResourceID != route.ResourceID || closure.OwnerScope != "attempt" || closure.OwnerID != route.AttemptID || closure.Kind != "proxy_route" || closure.DeviceID != expected.DeviceID || closure.Status != "pending" {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.info.EndpointID, expected.WorkspaceID, &stored)
	if err != nil || stored.RouteID != "" || stored.State != "planned" {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	var session Session
	sessionRevision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &session)
	if err != nil || !sameSession(session, expected) {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	stored.RouteID = route.RouteID
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Expected: &sessionRevision, ReadOnly: true}, {Kind: "network_endpoint", ID: stored.EndpointID, Workspace: session.WorkspaceID, Value: stored, Expected: &revision}, {Kind: "proxy_route", ID: route.RouteID, Workspace: session.WorkspaceID, Value: route, CreateOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: session.WorkspaceID, Value: closure, CreateOnly: true}}
	if route.Platform == "android" && session.Capture.Scope.Requested.Kind == "apps" {
		proof, ok := ctx.Value(androidCaptureCarrierProofKey{}).(androidCaptureCarrierProof)
		if !ok || route.ConnectionGeneration != proof.device.ConnectionGeneration || route.DebugTarget != proof.device.DebugTarget {
			return errors.New("ANDROID_CAPTURE_CURRENT_CARRIER_PROOF_REQUIRED")
		}
		guards, err := androidCaptureCarrierGuards(ctx, session, proof.device)
		if err != nil {
			return err
		}
		docs = append(docs, guards...)
	}
	if err := n.DB.Batch(ctx, docs, "network.endpoint_route_planned", stored.EndpointID, nil); err != nil {
		return err
	}
	e.info = stored
	return nil
}

func (n *Netplane) RunEndpoints(ctx context.Context, workspace, run, device string) ([]contracts.NetworkAttemptEndpoint, error) {
	rows, err := n.DB.RunNetworkEndpoints(ctx, workspace, run, device)
	if err != nil {
		return nil, err
	}
	out := []contracts.NetworkAttemptEndpoint{}
	for _, raw := range rows {
		var e contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}
