package devicehostroute

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// UpstreamOwner is the frozen capture request's device scope, not UI liveness.
// It is private Engine wiring; no route or native ownership is rewritten.
type UpstreamOwner struct {
	WorkspaceID, SessionID, BindingID, FlowID   string
	DeviceID, PlatformIdentityRef, BootIdentity string
}

type UpstreamUse struct {
	Owner                                               UpstreamOwner
	RouteID, RelayID, ConnectionID, OwnerHash, ProofRef string
	DeviceAddress, HostAddress, CarrierAddress          string
}

type upstreamAdmission struct {
	done     chan struct{}
	use      UpstreamUse
	err      error
	canceled bool // relay.mu protects pending admission and cancellation.
}

// DialUpstream selects only a current owned reverse relay. selected remains true
// on every failure after selection: callers must not dial the device address in
// the host namespace or try a different route after an unconfirmed admission.
func (m *Manager) DialUpstream(ctx context.Context, owner UpstreamOwner, network, address string) (conn net.Conn, selected bool, err error) {
	target, parseErr := netip.ParseAddrPort(address)
	if parseErr != nil {
		return nil, false, nil
	}
	m.mu.Lock()
	var live *relay
	for _, r := range m.relays {
		route := r.selection.Route
		if route.WorkspaceID != owner.WorkspaceID || route.DeviceID != owner.DeviceID || route.Kind != "reverse" {
			continue
		}
		endpoint, e := netip.ParseAddrPort(route.DeviceAddress)
		if e != nil || endpoint != target {
			continue
		}
		if live != nil {
			m.mu.Unlock()
			return nil, true, errors.New("HOST_ROUTE_UPSTREAM_OWNER_CONFLICT")
		}
		live = r
	}
	closing := m.closing
	m.mu.Unlock()
	if live == nil {
		return nil, false, nil
	}
	if closing {
		return nil, true, errors.New("DEVICE_ROUTE_HOST_STOPPING")
	}
	if owner.WorkspaceID == "" || owner.DeviceID == "" || owner.PlatformIdentityRef == "" || owner.BootIdentity == "" {
		return nil, true, errors.New("HOST_ROUTE_UPSTREAM_SOURCE_REQUIRED")
	}
	unlock, err := m.lock(ctx, live.selection.Route.RouteID)
	if err != nil {
		return nil, true, err
	}
	defer unlock()
	route, closure, _, _, err := m.load(ctx, owner.WorkspaceID, live.selection.Route.RouteID)
	if err != nil {
		return nil, true, err
	}
	if route.WorkspaceID != owner.WorkspaceID || route.DeviceID != owner.DeviceID || route.PlatformIdentityRef != owner.PlatformIdentityRef || route.BootIdentity != owner.BootIdentity || route.DeviceAddress != address || route.Kind != "reverse" || route.State != "ready" || route.ProofRef == "" || closure.Status != "pending" || closure.ProofRef != route.ProofRef || route.StudioInstance != m.studio || route.RelayID != live.id || routeOwner(route) != live.selection.OwnerHash || route.HostAddress != live.upstream || route.CarrierAddress != live.listener.Addr().String() {
		return nil, true, errors.New("HOST_ROUTE_UPSTREAM_OWNER_CHANGED")
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, true, errors.New("HOST_ROUTE_UPSTREAM_TCP_REQUIRED")
	}
	live.mu.Lock()
	if live.closing || live.closeErr != nil || live.capture != nil || live.lease != "" || len(live.attachments) != 0 {
		live.mu.Unlock()
		return nil, true, errors.New("HOST_ROUTE_UPSTREAM_RELAY_UNAVAILABLE")
	}
	// Holding relay.mu until the local endpoint is registered prevents Accept
	// from racing ahead of this handoff. The route lane excludes attach/close;
	// it is released only after real Accept publication and producer tracking.
	conn, err = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, "tcp", route.CarrierAddress)
	if err != nil {
		live.mu.Unlock()
		return nil, true, err
	}
	a := &upstreamAdmission{done: make(chan struct{}), use: UpstreamUse{Owner: owner, RouteID: route.RouteID, RelayID: live.id, OwnerHash: routeOwner(route), ProofRef: route.ProofRef, DeviceAddress: route.DeviceAddress, HostAddress: route.HostAddress, CarrierAddress: route.CarrierAddress}}
	if live.upstreamAdmissions == nil {
		live.upstreamAdmissions = map[string]*upstreamAdmission{}
	}
	addressKey := conn.LocalAddr().String()
	live.upstreamAdmissions[addressKey] = a
	live.mu.Unlock()
	select {
	case <-a.done:
		if a.err != nil {
			return nil, true, errors.Join(a.err, closeUpstreamConn(conn))
		}
		return conn, true, nil
	case <-ctx.Done():
		// Leave the exact canceled marker for Accept (or listener exit) to consume.
		// A later capture attachment must never adopt this abandoned socket.
		live.mu.Lock()
		if live.upstreamAdmissions[addressKey] == a {
			a.canceled = true
		}
		live.mu.Unlock()
		return nil, true, errors.Join(ctx.Err(), closeUpstreamConn(conn))
	}
}

func closeUpstreamConn(conn net.Conn) error {
	err := conn.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
