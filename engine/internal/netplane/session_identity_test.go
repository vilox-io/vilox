package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"encoding/json"
	"io"
	"testing"
)

func sessionBody(t *testing.T, n *Netplane, s Session) string {
	t.Helper()
	c := proxyClient(t, s)
	defer c.CloseIdleConnections()
	r, err := c.Get("http://session.invalid/home")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestSameDeviceSessionsHaveIndependentRulesBorrowAndClosure(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	first := openMock(t, n, "first")
	second := openMock(t, n, "second")
	if first.SessionID == second.SessionID || first.Address == second.Address || first.DeviceID != second.DeviceID {
		t.Fatal(first, second)
	}
	// A shared Mock revision can target both listeners without merging ownership.
	result, err := applyRules(t, n, ctx, "w", []string{first.SessionID, second.SessionID}, map[string]string{first.SessionID: first.Generation, second.SessionID: second.Generation}, []Rule{{ID: "shared", Action: "mock", Status: 200, Body: "shared"}})
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	first = capturedSession(t, n, first.SessionID)
	second = capturedSession(t, n, second.SessionID)
	for _, s := range []Session{first, second} {
		if got := sessionBody(t, n, s); got != "shared" {
			t.Fatal(got)
		}
	}
	if _, err := n.Borrow(ctx, "w", first.SessionID, "foreign-device", "run"); err == nil || err.Error() != "NETWORK_SESSION_DEVICE_MISMATCH" {
		t.Fatal("wrong associated device borrowed", err)
	}
	if _, err := n.Borrow(ctx, "w", "", first.DeviceID, "run"); err == nil {
		t.Fatal("unspecified session guessed from device")
	}
	if _, err := n.Borrow(ctx, "w", first.SessionID, first.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	if !n.Configured("w", second.SessionID, second.DeviceID) || sessionBody(t, n, second) != "shared" {
		t.Fatal("selected borrow paused neighbor")
	}
	if n.Configured("w", first.SessionID, first.DeviceID) {
		t.Fatal("borrowed listener advertised manual-ready")
	}
	if _, err := n.CloseRun(ctx, "w", second.SessionID, second.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	if sessionBody(t, n, second) != "shared" {
		t.Fatal("foreign run closure changed manual producer")
	}
	if _, err := n.CloseRun(ctx, "w", first.SessionID, first.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Resume(ctx, "w", capturedSession(t, n, first.SessionID)); err != nil {
		t.Fatal(err)
	}
	if err := n.CloseSession(ctx, "w", first.SessionID); err != nil {
		t.Fatal(err)
	}
	if sessionBody(t, n, second) != "shared" {
		t.Fatal("session close retired neighbor")
	}
}

func TestStandaloneSessionsSurviveIndependentCloseAndExplicitRecovery(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	var sessions []Session
	for _, body := range []string{"one", "two"} {
		s, err := n.Open(ctx, Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: body, Action: "mock", Status: 200, Body: body}}})
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}
	if _, err := n.Borrow(ctx, "w", sessions[0].SessionID, "device", "run"); err == nil {
		t.Fatal("standalone session auto-bound to phone")
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for i, s := range sessions {
		var binding contracts.Binding
		if _, err := n.DB.Get(ctx, "binding", s.BindingID, &binding); err != nil || binding.State != "sealed" {
			t.Fatal("recovery missed exact session binding", binding, err)
		}
		current := capturedSession(t, n, s.SessionID)
		if current.State != "paused" {
			t.Fatal("startup silently resumed proxy", current)
		}
		resumed, err := n.Resume(ctx, "w", current)
		if err != nil {
			t.Fatal(err)
		}
		sessions[i] = resumed
		if got := sessionBody(t, n, resumed); got != []string{"one", "two"}[i] {
			t.Fatal(got)
		}
	}
	if err := n.CloseSession(ctx, "w", sessions[0].SessionID); err != nil {
		t.Fatal(err)
	}
	if got := sessionBody(t, n, sessions[1]); got != "two" {
		t.Fatal(got)
	}
}

func TestStandaloneRouteRejectedBeforePlatformEffects(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	probe := &directRouteProbe{}
	n.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"ios": probe}, "studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	s, err := n.Open(ctx, Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(ctx, "w", s.SessionID, contracts.Device{DeviceID: "phone", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:phone", DebugTarget: "phone"}, contracts.ProxyRouteRequest{Kind: "direct"}); err == nil || err.Error() != "NETWORK_DEVICE_ASSOCIATION_REQUIRED" {
		t.Fatal(err)
	}
	rows, err := n.DB.List(ctx, "proxy_route", "w")
	if err != nil || len(rows) != 0 || probe.opens.Load() != 0 {
		t.Fatal("route side effect preceded association check", len(rows), err)
	}
	saved := capturedSession(t, n, s.SessionID)
	raw, _ := json.Marshal(saved)
	if saved.DeviceID != "" || saved.RouteID != "" || saved.State != "active" {
		t.Fatal(string(raw))
	}
}

func TestSameDeviceListenersKeepActualReverseRoutePortExclusive(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	probe := &recoveryReverseProbe{}
	n.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"android": probe}, "studio", n.ClaimProxyRoute, n.VerifyProxyListener)
	open := func() Session {
		t.Helper()
		s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "phone", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "ok", Action: "mock", Status: 200, Body: "alive"}}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first, second := open(), open()
	d := contracts.Device{DeviceID: "phone", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:one-hardware", DebugTarget: "fixture"}
	route, err := n.PrepareProxyRoute(ctx, "w", first.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(ctx, "w", second.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err == nil || err.Error() != "PROXY_ROUTE_PORT_OWNER_UNRESOLVED" || probe.open.Load() != 1 {
		t.Fatal("same physical slot acquired by another listener", err, probe.open.Load())
	}
	other, err := n.PrepareProxyRoute(ctx, "w", second.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18900})
	if err != nil || other.ProxyAddress == route.ProxyAddress || probe.open.Load() != 2 {
		t.Fatal("different declared slot blocked", other, err)
	}
	if err := n.CloseSession(ctx, "w", first.SessionID); err != nil {
		t.Fatal(err)
	}
	if !n.Configured("w", second.SessionID, "phone") || sessionBody(t, n, second) != "alive" {
		t.Fatal("route close retired neighboring capture")
	}
	var saved contracts.ProxyRoute
	if _, err := n.DB.Get(ctx, "proxy_route", other.RouteID, &saved); err != nil || saved.State != "ready" || saved.SessionID != second.SessionID {
		t.Fatal("closure rewrote another route", saved, err)
	}
}
