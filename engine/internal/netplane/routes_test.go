package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// This adapter tests only the direct-route descriptor lifecycle. Real sockets,
// sessions, bindings and CAS transactions are exercised by Netplane itself.
type directRouteProbe struct {
	planning func()
	opening  func()
	closing  func() error
	opens    atomic.Int64
	closes   atomic.Int64
}

func (p *directRouteProbe) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	if p.planning != nil {
		p.planning()
	}
	return proxyroute.DirectPlan(), nil
}
func (p *directRouteProbe) OpenProxyRoute(_ context.Context, route proxyroute.Route) (string, error) {
	p.opens.Add(1)
	if p.opening != nil {
		p.opening()
	}
	return proxyroute.Proof("direct-ready", route), nil
}
func (p *directRouteProbe) CloseProxyRoute(_ context.Context, route proxyroute.Route, _ contracts.Device, _ func() error) (string, error) {
	p.closes.Add(1)
	if p.closing != nil {
		if err := p.closing(); err != nil {
			return "", err
		}
	}
	return proxyroute.Proof("direct-closed", route), nil
}
func (*directRouteProbe) VerifyProxyRoute(context.Context, proxyroute.Route) error { return nil }
func (*directRouteProbe) ConfirmProxyRouteAbsent(_ context.Context, route proxyroute.Route) (string, error) {
	return proxyroute.Proof("direct-closed", route), nil
}

func routeNet(t *testing.T) (*Netplane, Session, contracts.Device, *directRouteProbe) {
	t.Helper()
	n := setupNet(t)
	p := &directRouteProbe{}
	n.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"ios": p}, "studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	d := contracts.Device{DeviceID: "device", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:selected", DebugTarget: "selected"}
	return n, s, d, p
}

func prepareDirect(t *testing.T, n *Netplane, s Session, d contracts.Device) contracts.ProxyRoute {
	t.Helper()
	r, err := n.PrepareProxyRoute(context.Background(), s.WorkspaceID, s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestProxyEndpointRequiresCurrentRunBinding(t *testing.T) {
	n, s, d, p := routeNet(t)
	route := prepareDirect(t, n, s, d)
	ctx := context.Background()
	if _, err := n.ProxyEndpoint(ctx, "w", s.SessionID, "device", "run", s.BindingID); err == nil {
		t.Fatal("manual binding granted run endpoint")
	}
	if _, err := n.Borrow(ctx, "w", s.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	b, err := n.ActivateRun(ctx, "w", "device", "run", s.SessionID, "attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := n.ProxyEndpoint(ctx, "w", s.SessionID, "device", "run", b.BindingID)
	if err != nil || endpoint.RouteID == route.RouteID || endpoint.ProxyAddress == s.Address || endpoint.EndpointID != b.EndpointID || endpoint.AttemptID != "attempt" {
		t.Fatal(endpoint, err)
	}
	if err := contracts.Validate("NetworkProxyEndpoint", endpoint); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][4]string{{"other", "device", "run", b.BindingID}, {"w", "other-device", "run", b.BindingID}, {"w", "device", "other-run", b.BindingID}, {"w", "device", "run", s.BindingID}} {
		if _, err := n.ProxyEndpoint(ctx, args[0], s.SessionID, args[1], args[2], args[3]); err == nil {
			t.Fatal("foreign endpoint admitted", args)
		}
	}
	if _, err := n.CloseRun(ctx, "w", s.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if p.closes.Load() != 1 {
		t.Fatal("run closure did not close only the attempt route")
	}
	if _, err := n.Routes.GetReady(ctx, "w", route.RouteID, "device"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Resume(ctx, "w", capturedSession(t, n, s.SessionID)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ProxyEndpoint(ctx, "w", s.SessionID, "device", "run", b.BindingID); err == nil {
		t.Fatal("restored manual session retained run endpoint")
	}
}

func TestProxyRouteReadyCannotHideActualListenerExit(t *testing.T) {
	n, s, d, _ := routeNet(t)
	route := prepareDirect(t, n, s, d)
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	n.mu.Unlock()
	_ = l.net.Close()
	select {
	case <-l.serveDone:
	case <-time.After(time.Second):
		t.Fatal("Serve did not exit")
	}
	if n.Configured("w", s.SessionID, "device") {
		t.Fatal("dead listener remains configured")
	}
	if err := n.VerifyProxyListener(context.Background(), "w", s.SessionID, "device", s.Address); err == nil {
		t.Fatal("DB active accepted as live listener")
	}
	if _, err := n.Routes.GetReady(context.Background(), "w", route.RouteID, "device"); err == nil {
		t.Fatal("dead proxy endpoint returned")
	}
	if err := n.CloseSession(context.Background(), "w", s.SessionID); err != nil {
		t.Fatal(err)
	}
}

func TestRoutePreparationCannotRaceBorrowOrSessionClosure(t *testing.T) {
	n, s, d, p := routeNet(t)
	entered, release := make(chan struct{}), make(chan struct{})
	p.opening = func() { close(entered); <-release }
	prepared := make(chan error, 1)
	go func() {
		_, err := n.PrepareProxyRoute(context.Background(), "w", s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"})
		prepared <- err
	}()
	<-entered
	if _, err := n.Borrow(context.Background(), "w", s.SessionID, "device", "run"); err == nil {
		t.Fatal("borrow raced a planned carrier effect")
	}
	closed := make(chan error, 1)
	go func() { closed <- n.CloseSession(context.Background(), "w", s.SessionID) }()
	deadline := time.After(time.Second)
	for {
		wake := n.DB.Wake()
		n.mu.Lock()
		closing := n.listeners[s.SessionID].closing
		n.mu.Unlock()
		if closing {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("close did not fence listener")
		}
	}
	close(release)
	if err := <-prepared; err == nil {
		t.Fatal("late ready published after close")
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	var current Session
	if _, err := n.DB.Get(context.Background(), "network_session", s.SessionID, &current); err != nil || current.State != "ended" {
		t.Fatal(current, err)
	}
	route, err := n.Routes.Get(context.Background(), "w", current.RouteID)
	if err != nil || route.State != "closed" || route.ProofRef == "" || p.opens.Load() != 1 || p.closes.Load() != 1 {
		t.Fatal(route, err, p.opens.Load(), p.closes.Load())
	}
}

func TestReadOnlyPlanningDoesNotReserveBorrowedSession(t *testing.T) {
	n, s, d, p := routeNet(t)
	entered, release := make(chan struct{}), make(chan struct{})
	p.planning = func() { close(entered); <-release }
	finished := make(chan error, 1)
	go func() {
		_, err := n.PrepareProxyRoute(context.Background(), "w", s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"})
		finished <- err
	}()
	<-entered
	if _, err := n.Borrow(context.Background(), "w", s.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-finished; err == nil || p.opens.Load() != 0 {
		t.Fatal("stale plan changed a borrowed session", err, p.opens.Load())
	}
	if _, err := n.CloseRun(context.Background(), "w", s.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Resume(context.Background(), "w", capturedSession(t, n, s.SessionID)); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyProvenClosedRouteCanBeReplacedAndHistorySurvives(t *testing.T) {
	n, s, d, p := routeNet(t)
	first := prepareDirect(t, n, s, d)
	if _, err := n.PrepareProxyRoute(context.Background(), "w", s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"}); err == nil || p.opens.Load() != 1 {
		t.Fatal("live route replaced", err)
	}
	if _, err := n.Routes.Close(context.Background(), "w", first.RouteID); err != nil {
		t.Fatal(err)
	}
	second := prepareDirect(t, n, s, d)
	if second.RouteID == first.RouteID {
		t.Fatal("closed route history overwritten")
	}
	if _, err := n.Routes.Close(context.Background(), "w", first.RouteID); err != nil || p.closes.Load() != 1 {
		t.Fatal("late close affected new route", err, p.closes.Load())
	}
	current, err := n.Routes.GetReady(context.Background(), "w", second.RouteID, "device")
	if err != nil || current.RouteID != second.RouteID {
		t.Fatal(current, err)
	}
}

func TestUnconfirmedRouteCleanupDoesNotSettleSessionOrNeighbor(t *testing.T) {
	n, s, d, p := routeNet(t)
	first := prepareDirect(t, n, s, d)
	neighbor, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "neighbor", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	p.closing = func() error { return errors.New("carrier unavailable") }
	if err := n.CloseSession(context.Background(), "w", s.SessionID); err == nil {
		t.Fatal("unknown route removal settled")
	}
	var stored Session
	_, err = n.DB.Get(context.Background(), "network_session", s.SessionID, &stored)
	if err != nil || stored.State != "unresolved" {
		t.Fatal(stored, err)
	}
	route, err := n.Routes.Get(context.Background(), "w", first.RouteID)
	if err != nil || route.State != "unresolved" || !n.Configured("w", neighbor.SessionID, neighbor.DeviceID) {
		t.Fatal(route, err)
	}
	if n.Configured("w", s.SessionID, s.DeviceID) {
		t.Fatal("retiring listener advertised live")
	}
	next, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: s.DeviceID, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil || next.SessionID == s.SessionID || next.Address == s.Address {
		t.Fatal("unresolved device route blocked an independent listener", next, err)
	}
	p.closing = nil
	if !n.Configured("w", next.SessionID, next.DeviceID) {
		t.Fatal("independent listener retired with unresolved neighbor")
	}
	if err := n.CloseSession(context.Background(), "w", s.SessionID); err != nil {
		t.Fatal("explicit closure could not reconcile original owner", err)
	}
	if _, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: s.DeviceID, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}}); err != nil {
		t.Fatal(err)
	}
}

func TestClaimCannotReuseAnotherUnresolvedReversePort(t *testing.T) {
	n, s, _, _ := routeNet(t)
	ctx := context.Background()
	old := contracts.ProxyRoute{RouteID: "old", WorkspaceID: "w", SessionID: "old-session", DeviceID: "old-alias", PlatformIdentityRef: "android:hardware", Kind: "reverse", State: "unresolved", ProxyAddress: "127.0.0.1:18899"}
	if err := n.DB.Put(ctx, "proxy_route", old.RouteID, "w", old); err != nil {
		t.Fatal(err)
	}
	route := contracts.ProxyRoute{RouteID: "planned", WorkspaceID: "w", SessionID: s.SessionID, DeviceID: s.DeviceID, PlatformIdentityRef: old.PlatformIdentityRef, Kind: "reverse", State: "planned", HostAddress: s.Address, ProxyAddress: old.ProxyAddress, ResourceID: "planned:route"}
	closure := contracts.ResourceClosure{ResourceID: route.ResourceID, Kind: "proxy_route", OwnerScope: "manual", OwnerID: s.SessionID, DeviceID: s.DeviceID, Status: "pending"}
	if err := n.ClaimProxyRoute(ctx, s, route, closure); err == nil {
		t.Fatal("missing mapping became ownership permission")
	}
	var current Session
	if _, err := n.DB.Get(ctx, "network_session", s.SessionID, &current); err != nil || current.RouteID != "" {
		t.Fatal("failed claim partially changed session", current, err)
	}
}
