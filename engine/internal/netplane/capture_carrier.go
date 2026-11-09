package netplane

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpncarrier"
	"dev.vilox/engine/internal/vpntunnel"
)

type captureCarrierRuntime struct {
	info    contracts.NetworkCaptureCarrier
	net     net.Listener
	host    *vpncarrier.Carrier
	closing bool
	retired *vpncarrier.Facts // Actual host-only closure; remote route/capture may remain unresolved.
}

func carrierResource(c contracts.NetworkCaptureCarrier) contracts.ResourceClosure {
	r := contracts.ResourceClosure{ResourceID: c.ResourceID, Kind: "vpn_packet_carrier", OwnerScope: "network_session", OwnerID: c.Owner.NetworkSessionID, DeviceID: c.Owner.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"carrierId": c.CarrierID, "captureId": c.Owner.CaptureID, "sessionId": c.Owner.NetworkSessionID, "bindingId": c.BindingID, "generation": c.Owner.Generation}}
	if c.AttemptID != "" {
		r.OwnerScope, r.OwnerID, r.RequiredForVerdict = "attempt", c.AttemptID, true
	}
	return r
}

// Plan an independent raw-IP port before any remote mutation. Allocating an
// unused address is not a retry of a native operation or an unknown route.
func (n *Netplane) reserveCaptureCarrier(ctx context.Context, s Session, b contracts.Binding, d contracts.Device, route contracts.ProxyRoute, owner contracts.NativeNetworkCaptureOwner) (contracts.NetworkCaptureCarrier, error) {
	occupied, err := n.Routes.OccupiedPorts(ctx, route)
	if err != nil {
		return contracts.NetworkCaptureCarrier{}, err
	}
	host, _, err := net.SplitHostPort(route.HostAddress)
	if err != nil {
		return contracts.NetworkCaptureCarrier{}, err
	}
	advertised, _, err := net.SplitHostPort(route.ProxyAddress)
	if err != nil {
		return contracts.NetworkCaptureCarrier{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, s) || l.current == nil || l.current.Info.BindingID != b.BindingID {
		return contracts.NetworkCaptureCarrier{}, errors.New("NETWORK_CAPTURE_BINDING_CHANGED")
	}
	rows, err := n.DB.List(ctx, "network_capture_carrier", "")
	if err != nil {
		return contracts.NetworkCaptureCarrier{}, err
	}
	reserved := map[string]bool{}
	for _, raw := range rows {
		var old contracts.NetworkCaptureCarrier
		if err = contracts.DecodeJSON(raw, &old); err != nil {
			return old, err
		}
		if old.State != "closed" {
			reserved[old.PlatformIdentityRef+":"+old.DeviceAddress] = true
		}
	}
	var ln net.Listener
	address := ""
	for port := 49152; port <= 65535; port++ {
		candidate := net.JoinHostPort(advertised, strconv.Itoa(port))
		if occupied[port] || candidate == route.ProxyAddress || reserved[d.PlatformIdentityRef+":"+candidate] {
			continue
		}
		ln, err = net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			address = candidate
			break
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return contracts.NetworkCaptureCarrier{}, err
		}
	}
	if ln == nil {
		return contracts.NetworkCaptureCarrier{}, errors.New("NETWORK_CAPTURE_CARRIER_PORT_SPACE_EXHAUSTED")
	}
	c := contracts.NetworkCaptureCarrier{CarrierID: store.ID("capture_carrier"), WorkspaceID: s.WorkspaceID, BindingID: b.BindingID, HostAddress: ln.Addr().String(), DeviceAddress: address, ResourceID: owner.CaptureID + ":carrier", Kind: route.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget, BootIdentity: d.BootIdentity, ConnectionGeneration: d.ConnectionGeneration, CreatedAt: store.Now(), Owner: owner, State: "planned", RunID: b.OwnerID, AttemptID: b.AttemptID}
	if b.OwnerScope == "manual" {
		c.RunID = ""
	}
	if err = contracts.Validate("NetworkCaptureCarrier", c); err == nil {
		var record harmonyCaptureRecord
		var revision int64
		record, revision, err = n.HarmonyCapture.record(ctx, s.WorkspaceID, owner.CaptureID)
		if err == nil {
			if record.CarrierID != "" || record.Plan.Owner != owner {
				err = errors.New("NETWORK_CAPTURE_CARRIER_OWNER_CHANGED")
			} else {
				record.CarrierID = c.CarrierID
				err = n.DB.Batch(ctx, []store.Doc{{Kind: "harmony_capture", ID: owner.CaptureID, Workspace: s.WorkspaceID, Expected: &revision, Value: record}, {Kind: "network_capture_carrier", ID: c.CarrierID, Workspace: s.WorkspaceID, CreateOnly: true, Value: c}, {Kind: "closure", ID: c.ResourceID, Workspace: s.WorkspaceID, CreateOnly: true, Value: carrierResource(c)}}, "network.capture_carrier_planned", c.CarrierID, nil)
			}
		}
	}
	if err != nil {
		_ = ln.Close()
		return c, err
	}
	n.carriers[c.CarrierID] = &captureCarrierRuntime{info: c, net: ln}
	return c, nil
}

func (n *Netplane) claimCarrierRoute(ctx context.Context, expected Session, route contracts.ProxyRoute, closure contracts.ResourceClosure) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	var s Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &s)
	if err != nil || !sameSession(s, expected) {
		return errors.New("PROXY_CARRIER_OWNER_CHANGED")
	}
	runtime := n.carriers[route.CarrierID]
	if runtime == nil || runtime.closing {
		return errors.New("PROXY_CARRIER_LISTENER_UNAVAILABLE")
	}
	var c contracts.NetworkCaptureCarrier
	cr, err := n.DB.GetInWorkspace(ctx, "network_capture_carrier", route.CarrierID, s.WorkspaceID, &c)
	if err != nil || captureHash(c) != captureHash(runtime.info) || c.State != "planned" || c.RouteID != "" || route.HostAddress != c.HostAddress || route.ProxyAddress != c.DeviceAddress || route.SessionID != c.Owner.NetworkSessionID || route.DeviceID != c.Owner.DeviceID || route.RunID != c.RunID || route.AttemptID != c.AttemptID || route.EndpointID != "" || closure.Kind != "proxy_route" || closure.Status != "pending" || closure.ResourceID != route.ResourceID || closure.DeviceID != c.Owner.DeviceID || closure.OwnerID != carrierResource(c).OwnerID || closure.OwnerScope != carrierResource(c).OwnerScope {
		return errors.New("PROXY_CARRIER_OWNER_CHANGED")
	}
	c.RouteID = route.RouteID
	if err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &sr}, {Kind: "network_capture_carrier", ID: c.CarrierID, Workspace: s.WorkspaceID, Value: c, Expected: &cr}, {Kind: "proxy_route", ID: route.RouteID, Workspace: s.WorkspaceID, Value: route, CreateOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: s.WorkspaceID, Value: closure, CreateOnly: true}}, "network.capture_carrier_route_planned", c.CarrierID, nil); err == nil {
		runtime.info = c
	}
	return err
}

func (n *Netplane) startCaptureCarrier(ctx context.Context, r harmonyCaptureRecord) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	runtime := n.carriers[r.CarrierID]
	if runtime == nil || runtime.closing {
		return errors.New("NETWORK_CAPTURE_CARRIER_UNAVAILABLE")
	}
	if runtime.host != nil {
		return nil
	}
	source := captureIngressSource{Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, CarrierID: r.CarrierID, Manual: r.AttemptID == ""}
	host, err := vpncarrier.Start(context.Background(), vpncarrier.Config{Listener: runtime.net, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, Token: r.Plan.CarrierToken, ProxyAddress: r.HostProxyAddress, DNSAddress: r.Plan.DNSAddress, ProxyDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return n.captureProxyDial(ctx, source, r.BindingID, address)
	}, OnEvent: func(event vpntunnel.Event) error { return n.captureCarrierEvent(r, event) }})
	if err != nil {
		return err
	}
	runtime.host = host
	return nil
}

func (n *Netplane) captureCarrierEvent(r harmonyCaptureRecord, event vpntunnel.Event) error {
	kind := "network.capture_transport"
	data := harmonyCaptureEvent(r)
	// A manual Session may publish a new rules binding while the VPN remains
	// owned. Each new TCP ingress selects that binding once; old connections
	// retain their original binding. Transport gaps conservatively cover the
	// current manual binding, without moving any already captured flow.
	if r.AttemptID == "" {
		n.mu.Lock()
		l := n.listeners[r.Plan.Owner.NetworkSessionID]
		if l != nil && l.session.Owner.Kind == "manual" && l.current != nil {
			r.BindingID = l.current.Info.BindingID
			data["bindingId"] = r.BindingID
		}
		n.mu.Unlock()
	}
	data["transport"] = event
	if nativeTransportGap(event) != "" {
		kind = "network.capture_gap"
		data["reason"] = "harmony_transport_undecoded"
		if event.EmptyBeforeApplication() || nativePacketRetainable(event) {
			return n.publishNativePreapplicationGap(context.Background(), r.WorkspaceID, r.BindingID, nil, data, nil)
		}
	}
	return n.DB.Append(context.Background(), r.WorkspaceID, kind, r.BindingID, data)
}

func (n *Netplane) captureCarrierReady(ctx context.Context, id string) error {
	n.mu.Lock()
	r := n.carriers[id]
	n.mu.Unlock()
	if r == nil || r.host == nil {
		return errors.New("NETWORK_CAPTURE_CARRIER_UNAVAILABLE")
	}
	if err := r.host.Ready(ctx); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.closing || n.carriers[id] != r {
		return errors.New("NETWORK_CAPTURE_CARRIER_RETIRING")
	}
	if r.info.State == "ready" {
		return nil
	}
	var stored contracts.NetworkCaptureCarrier
	revision, err := n.DB.GetInWorkspace(ctx, "network_capture_carrier", id, r.info.WorkspaceID, &stored)
	if err != nil || captureHash(stored) != captureHash(r.info) {
		return errors.New("NETWORK_CAPTURE_CARRIER_OWNER_CHANGED")
	}
	stored.State = "ready"
	if err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_capture_carrier", ID: id, Workspace: stored.WorkspaceID, Expected: &revision, Value: stored}}, "network.capture_carrier_ready", id, map[string]any{"facts": r.host.Snapshot()}); err == nil {
		r.info = stored
	}
	return err
}

// Stop and Wait prove only host resources. The caller separately retires the
// native TUN and its final journal before claiming complete capture closure.
func (n *Netplane) retireCaptureCarrier(ctx context.Context, workspace, id string, hostInterrupted bool) (vpncarrier.Facts, error) {
	n.mu.Lock()
	r := n.carriers[id]
	if r != nil {
		r.closing = true
	}
	n.mu.Unlock()
	var c contracts.NetworkCaptureCarrier
	if _, err := n.DB.GetInWorkspace(ctx, "network_capture_carrier", id, workspace, &c); err != nil {
		return vpncarrier.Facts{}, err
	}
	if c.State == "closed" {
		var closure contracts.ResourceClosure
		if _, err := n.DB.GetInWorkspace(ctx, "closure", c.ResourceID, workspace, &closure); err != nil {
			return vpncarrier.Facts{}, err
		}
		want := carrierResource(c)
		if closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status != "closed" || closure.ProofRef == "" {
			return vpncarrier.Facts{}, errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED")
		}
		return vpncarrier.Facts{ListenerClosed: true, SocketClosed: true, TunnelRetired: true, ProducersRetired: true}, nil
	}
	expectedCarrier := c
	facts := vpncarrier.Facts{}
	var err error
	if r == nil && !hostInterrupted {
		return facts, errors.New("NETWORK_CAPTURE_CARRIER_HOST_UNCONFIRMED")
	}
	if r == nil {
		facts.ListenerClosed = true
		facts.SocketClosed = true
		facts.TunnelRetired = true
		facts.ProducersRetired = true
	} else {
		facts, err = n.stopCaptureCarrierHost(ctx, r)
	}
	closed := facts.ListenerClosed && facts.SocketClosed && facts.TunnelRetired && facts.ProducersRetired
	if !closed {
		return facts, errors.Join(err, errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED"))
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	cr, readErr := n.DB.GetInWorkspace(persist, "network_capture_carrier", id, workspace, &c)
	if readErr != nil {
		return facts, readErr
	}
	if captureHash(c) != captureHash(expectedCarrier) {
		return facts, errors.New("NETWORK_CAPTURE_CARRIER_OWNER_CHANGED")
	}
	var closure contracts.ResourceClosure
	rr, readErr := n.DB.GetInWorkspace(persist, "closure", c.ResourceID, workspace, &closure)
	want := carrierResource(c)
	if readErr != nil || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) {
		return facts, errors.New("NETWORK_CAPTURE_CARRIER_OWNER_CHANGED")
	}
	c.State = "closed"
	closure.Status, closure.ProofRef = "closed", "vpn-carrier-retired:"+id+":"+captureHash(facts)
	kind, subject := "network.capture_carrier_retired", id
	data := map[string]any{"facts": facts, "transportError": errorString(err), "carrierId": id, "captureSourceId": c.Owner.CaptureID, "bindingId": c.BindingID, "sessionId": c.Owner.NetworkSessionID, "deviceId": c.Owner.DeviceID}
	if err != nil {
		kind, subject = "network.capture_gap", c.BindingID
		data["reason"] = "harmony_host_transport_unconfirmed"
	}
	readErr = n.DB.Batch(persist, []store.Doc{{Kind: "network_capture_carrier", ID: id, Workspace: workspace, Value: c, Expected: &cr}, {Kind: "closure", ID: c.ResourceID, Workspace: workspace, Value: closure, Expected: &rr}}, kind, subject, data)
	if readErr == nil {
		if r != nil {
			r.info = c
		}
		delete(n.carriers, id)
	}
	// Joined packet producers no longer own the device's capture slot. Their
	// separate route obligation retains its port until absence is confirmed.
	return facts, readErr
}

func (n *Netplane) closeCaptureCarrierRoute(ctx context.Context, c contracts.NetworkCaptureCarrier) error {
	if c.RouteID == "" {
		return nil
	}
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	_, err := n.Routes.Close(ctx, c.WorkspaceID, c.RouteID)
	return err
}

func (n *Netplane) stopCaptureCarrierHost(ctx context.Context, r *captureCarrierRuntime) (vpncarrier.Facts, error) {
	n.mu.Lock()
	r.closing = true
	host := r.host
	previous := r.retired
	n.mu.Unlock()
	if previous != nil {
		return *previous, nil
	}
	var facts vpncarrier.Facts
	var err error
	if host != nil {
		host.Stop()
		facts, err = host.Wait(ctx)
	} else {
		err = r.net.Close()
		facts.ListenerClosed = err == nil || errors.Is(err, net.ErrClosed)
		facts.SocketClosed, facts.TunnelRetired, facts.ProducersRetired = true, true, true
		if errors.Is(err, net.ErrClosed) {
			err = nil
		}
	}
	if facts.ListenerClosed && facts.SocketClosed && facts.TunnelRetired && facts.ProducersRetired {
		n.mu.Lock()
		r.retired = &facts
		n.mu.Unlock()
	}
	return facts, err
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
