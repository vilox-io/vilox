package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRestartDoesNotRevivePreviouslyReadyRoute(t *testing.T) {
	n, session, device, probe := routeNet(t)
	route := prepareDirect(t, n, session, device)
	// Model loss of this host's transport without executing the graceful route
	// teardown. No remote mapping absence follows from these local facts.
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	l.closing = true
	n.mu.Unlock()
	_ = l.net.Close()
	_ = l.server.Close()
	<-l.serveDone
	if _, err := n.closeBindings(context.Background(), l, ""); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	delete(n.listeners, session.SessionID)
	n.mu.Unlock()
	if err := n.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	interrupted, err := n.Routes.Get(context.Background(), "w", route.RouteID)
	if err != nil || interrupted.State != "unresolved" || probe.closes.Load() != 0 {
		t.Fatal(interrupted, err, probe.closes.Load())
	}
	resumed, err := n.Resume(context.Background(), "w", capturedSession(t, n, session.SessionID))
	if err != nil || resumed.State != "active" || resumed.RouteID != route.RouteID {
		t.Fatal(resumed, err)
	}
	if _, err := n.Routes.GetReady(context.Background(), "w", route.RouteID, device.DeviceID); err == nil || probe.opens.Load() != 1 {
		t.Fatal("capture resume silently restored route", err, probe.opens.Load())
	}
}

func TestClosingDuringActivationCannotOverwriteSealedProducer(t *testing.T) {
	n := setupNet(t)
	session := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", session.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ActivateRun(ctx, "w", "device", "run", session.SessionID, "first", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	old := l.current
	n.mu.Unlock()
	if !old.enter() {
		t.Fatal("first producer already stopped")
	}
	left := false
	defer func() {
		if !left {
			old.Active.Add(-1)
		}
	}()
	activation := make(chan error, 1)
	go func() {
		_, err := n.ActivateRun(ctx, "w", "device", "run", session.SessionID, "first", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
		activation <- err
	}()
	var next *runtimeBinding
	deadline := time.After(time.Second)
	for next == nil {
		wake := n.DB.Wake()
		n.mu.Lock()
		if l.current != nil && l.current != old {
			next = l.current
		}
		n.mu.Unlock()
		if next == nil {
			select {
			case <-wake:
			case <-deadline:
				t.Fatal("activation was not planned")
			}
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- n.Close() }()
	deadline = time.After(time.Second)
	for {
		wake := n.DB.Wake()
		n.mu.Lock()
		closing := l.closing
		n.mu.Unlock()
		if closing {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("shutdown did not fence activation")
		}
	}
	old.Active.Add(-1)
	left = true
	if err := <-activation; err == nil {
		t.Fatal("closing listener activated new binding")
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	var stored contracts.Binding
	if _, err := n.DB.Get(ctx, "binding", next.Info.BindingID, &stored); err != nil || stored.State != "sealed" || stored.Ready {
		t.Fatal("late activation invalidated seal", stored, err)
	}
}

// Only the external carrier is modeled. SQLite ownership, TCP listeners,
// bindings, startup recovery, session closure and replacement claims are real.
type recoveryReverseProbe struct {
	open, close, inspected atomic.Int64
	present                atomic.Bool
	occupied               map[int]bool
	inventoryError         error
}

func (p *recoveryReverseProbe) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return p.occupied, p.inventoryError
}

func (*recoveryReverseProbe) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"direction": "reverse"}, nil
}
func (p *recoveryReverseProbe) OpenProxyRoute(_ context.Context, route proxyroute.Route) (string, error) {
	p.open.Add(1)
	p.present.Store(true)
	return proxyroute.Proof("test-carrier-ready", route), nil
}
func (p *recoveryReverseProbe) CloseProxyRoute(_ context.Context, route proxyroute.Route, _ contracts.Device, beforeDispatch func() error) (string, error) {
	if p.present.Load() {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	p.close.Add(1)
	p.present.Store(false)
	return proxyroute.Proof("test-carrier-removed", route), nil
}
func (p *recoveryReverseProbe) ConfirmProxyRouteAbsent(_ context.Context, route proxyroute.Route) (string, error) {
	p.inspected.Add(1)
	if p.present.Load() {
		return "", errors.New("test-carrier-still-present")
	}
	return proxyroute.Proof("test-carrier-absent-readonly", route), nil
}
func (p *recoveryReverseProbe) VerifyProxyRoute(context.Context, proxyroute.Route) error {
	if !p.present.Load() {
		return errors.New("test-carrier-absent")
	}
	return nil
}

func TestRestartRouteAbsenceCanCloseOriginalSessionAndPermitNewClaim(t *testing.T) {
	ctx := context.Background()
	n := setupNet(t)
	probe := &recoveryReverseProbe{}
	adapters := map[string]proxyroute.Adapter{"android": probe}
	n.Routes = proxyroute.New(n.DB, adapters, "prior-studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	session, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{DeviceID: session.DeviceID, Platform: "android", Kind: "physical", PlatformIdentityRef: "android:hardware", DebugTarget: "selected"}
	request := contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}
	original, err := n.PrepareProxyRoute(ctx, "w", session.SessionID, device, request)
	if err != nil {
		t.Fatal(err)
	}

	// Lose the old host transport without declaring the phone mapping absent.
	n.mu.Lock()
	oldListener := n.listeners[session.SessionID]
	oldListener.closing = true
	n.mu.Unlock()
	_ = oldListener.net.Close()
	_ = oldListener.server.Close()
	<-oldListener.serveDone
	if _, err := n.closeBindings(ctx, oldListener, ""); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	delete(n.listeners, session.SessionID)
	n.mu.Unlock()
	n.Routes = proxyroute.New(n.DB, adapters, "new-studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	interrupted, err := n.Routes.Get(ctx, "w", original.RouteID)
	if err != nil || interrupted.State != "unresolved" || probe.close.Load() != 0 || probe.inspected.Load() != 0 {
		t.Fatal("startup touched the remote mapping", interrupted, err)
	}

	// A newly bound listener is a different session. Closing the old record
	// must never retire it, even though both refer to the same device.
	next, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: device.DeviceID, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(ctx, "w", next.SessionID, device, request); err == nil || !strings.Contains(err.Error(), "PROXY_ROUTE_PORT_OWNER_UNRESOLVED") || probe.open.Load() != 1 {
		t.Fatal("unclosed original route lost its port fence", err, probe.open.Load())
	}
	if err := n.CloseSession(ctx, "w", session.SessionID); err == nil || probe.close.Load() != 0 || probe.inspected.Load() != 1 || !n.Configured("w", next.SessionID, device.DeviceID) {
		t.Fatal("present prior mapping was removed or neighbor listener retired", err)
	}
	var oldSession Session
	if _, err := n.DB.Get(ctx, "network_session", session.SessionID, &oldSession); err != nil || oldSession.State != "unresolved" {
		t.Fatal(oldSession, err)
	}
	if _, err := n.PrepareProxyRoute(ctx, "w", next.SessionID, device, request); err == nil || probe.open.Load() != 1 {
		t.Fatal("unconfirmed close released original port", err)
	}

	// This is a controlled test fact representing independent mapping removal;
	// no native deletion is dispatched by the new Studio.
	probe.present.Store(false)
	if err := n.CloseSession(ctx, "w", session.SessionID); err != nil {
		t.Fatal(err)
	}
	closed, err := n.Routes.Get(ctx, "w", original.RouteID)
	var closure contracts.ResourceClosure
	_, closureErr := n.DB.Get(ctx, "closure", original.ResourceID, &closure)
	_, sessionErr := n.DB.Get(ctx, "network_session", session.SessionID, &oldSession)
	if err != nil || closureErr != nil || sessionErr != nil || closed.State != "closed" || closed.ProofRef == "" || closure.Status != "closed" || closure.ProofRef != closed.ProofRef || oldSession.State != "ended" || probe.close.Load() != 0 || !n.Configured("w", next.SessionID, device.DeviceID) {
		t.Fatal("absence did not settle the exact owner", closed, closure, oldSession, err, closureErr, sessionErr)
	}
	replacement, err := n.PrepareProxyRoute(ctx, "w", next.SessionID, device, request)
	if err != nil || replacement.RouteID == original.RouteID || probe.open.Load() != 2 {
		t.Fatal(replacement, err)
	}
	if _, err := n.Routes.Close(ctx, "w", original.RouteID); err != nil || probe.inspected.Load() != 2 || probe.close.Load() != 0 || !probe.present.Load() {
		t.Fatal("late historical close touched replacement mapping", err)
	}
	if _, err := n.Routes.GetReady(ctx, "w", replacement.RouteID, device.DeviceID); err != nil {
		t.Fatal(err)
	}
}
