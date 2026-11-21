package netplane

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

func (f *androidCaptureFixture) neighbor(t *testing.T, n *Netplane, device contracts.Device, port int64) Session {
	t.Helper()
	prep := contracts.PreparationRecord{PreparationID: device.PreparationID, WorkspaceID: "w", DeviceID: device.DeviceID, Kind: "native", State: "completed", CandidateDevice: device}
	if err := n.DB.Batch(t.Context(), []store.Doc{{Kind: "device", ID: device.DeviceID, Value: device}, {Kind: "preparation", ID: device.PreparationID, Workspace: "w", Value: prep}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := f.registry.Bind(device, f.agent); err != nil {
		t.Fatal(err)
	}
	s, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: device.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: f.p.ID}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(t.Context(), "w", s.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: port}); err != nil {
		t.Fatal(err)
	}
	return capturedSession(t, n, s.SessionID)
}

func TestAndroidCaptureReopenOfflineOwnerDoesNotBlockHealthyDeviceOrEngineReadiness(t *testing.T) {
	f := androidCaptureNet(t)
	offline := f.prepare(t, "offline-prepare")
	d := f.device
	d.DeviceID, d.PreparationID = "healthy-device", "healthy-preparation"
	s := f.neighbor(t, f.n, d, 19381)
	healthy, err := f.n.AndroidCapture.Prepare(t.Context(), f.p, "w", s.SessionID, "healthy-prepare", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
	if err != nil {
		t.Fatal(err)
	}
	f.native.mu.Lock()
	f.native.offline[offline.CaptureID] = true
	f.native.mu.Unlock()
	f.reopen(t)
	// This is the Engine startup callback contract: per-device uncertainty is
	// persisted and returned in inventory, while a real storage failure aborts.
	ready := false
	var inventory []contracts.AndroidNetworkCapture
	startup := func() error {
		var err error
		inventory, err = f.n.AndroidCapture.RecoverReadOnly(t.Context())
		if err == nil {
			ready = true
		}
		return err
	}
	if err := startup(); err != nil || !ready || len(inventory) != 2 {
		t.Fatal("offline device blocked Engine readiness", inventory, err)
	}
	byID := map[string]contracts.AndroidNetworkCapture{}
	for _, c := range inventory {
		byID[c.CaptureID] = c
	}
	if c := byID[offline.CaptureID]; c.State != "unresolved" || c.ErrorCode != "ANDROID_CAPTURE_NATIVE_UNCONFIRMED" || c.ProofRef != "" {
		t.Fatal("offline owner was erased", c)
	}
	if c := byID[healthy.CaptureID]; c.State != "consent_required" || c.ErrorCode != "" || c.NativeResult.PlanHash == "" {
		t.Fatal("healthy lane did not reconcile", c)
	}
	var owner androidCaptureOwner
	if _, err := f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner); err != nil || owner.CaptureID != offline.CaptureID || owner.WorkspaceID != "w" {
		t.Fatal("offline capture lost exclusive device owner", owner, err)
	}
	var closure contracts.ResourceClosure
	if _, err := f.n.DB.Get(t.Context(), "closure", offline.ResourceID, &closure); err != nil || closure.Status != "unresolved" || closure.ProofRef != "" {
		t.Fatal("offline capture closure was fabricated", closure, err)
	}
	if f.native.count("prepare") != 2 || f.native.count("status") != 2 || f.native.count("stop") != 0 || f.native.count("start") != 0 {
		t.Fatal("startup re-dispatched mutation", f.native.calls)
	}
}

func TestAndroidCaptureRecoveryStoredOwnerMismatchRemainsFatal(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.prepare(t, "prepare")
	r, _, err := f.n.AndroidCapture.record(t.Context(), "w", c.CaptureID)
	if err != nil {
		t.Fatal(err)
	}
	r.Capture.Owner.Generation = "different-stored-owner"
	if err := f.n.DB.Put(t.Context(), "android_capture", c.CaptureID, "w", r); err != nil {
		t.Fatal(err)
	}
	_, err = f.n.AndroidCapture.RecoverReadOnly(t.Context())
	if err == nil || f.native.count("status") != 0 {
		t.Fatal("corrupt owner was treated as offline lane", err)
	}
	var uncertainty *androidCaptureUncertainty
	if errors.As(err, &uncertainty) {
		t.Fatal("storage structure corruption was swallowed", err)
	}
	// Restore only our deliberately corrupted fixture, so ordinary teardown
	// can close its own resources through the real owner path.
	r.Capture.Owner = r.Plan.Owner
	if err := f.n.DB.Put(context.Background(), "android_capture", c.CaptureID, "w", r); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidCaptureDeviceClaimCrossesIndependentNetplaneMutexes(t *testing.T) {
	f := androidCaptureNet(t)
	next := New(f.n.DB, f.n.Evidence)
	next.Routes = proxyroute.New(next.DB, map[string]proxyroute.Adapter{"android": &directRouteProbe{}}, "capture-engine", next.ClaimProxyRoute, next.VerifyProxyListener)
	if err := next.ConfigureAndroidCapture(AndroidCaptureConfig{Adapter: f.adapter, EngineInstance: "capture-engine"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	second := f.neighbor(t, next, f.device, 19381)
	gate := make(chan struct{})
	f.native.mu.Lock()
	f.native.prepareGate = gate
	f.native.mu.Unlock()
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, n := range []*Netplane{f.n, next} {
		go func(i int, n *Netplane) {
			<-start
			session := f.session.SessionID
			if i == 1 {
				session = second.SessionID
			}
			_, err := n.AndroidCapture.Prepare(t.Context(), f.p, "w", session, "independent-"+string(rune('a'+i)), []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
			results <- err
		}(i, n)
	}
	close(start)
	if err := <-results; err == nil {
		t.Fatal("both independent owners admitted")
	}
	close(gate)
	if err := <-results; err != nil || f.native.count("prepare") != 1 {
		t.Fatal("global CAS failed", err, f.native.count("prepare"))
	}
}

func TestAndroidCaptureActiveDeviceOwnerBlocksOtherSessionBorrowAndRouteClaim(t *testing.T) {
	f := androidCaptureNet(t)
	second := f.neighbor(t, f.n, f.device, 19381)
	_ = f.prepare(t, "capture-first")
	if _, err := f.n.Borrow(t.Context(), "w", second.SessionID, f.device.DeviceID, "run"); err == nil || err.Error() != "ANDROID_CAPTURE_CLEANUP_REQUIRED" {
		t.Fatal("other session borrowed the VPN-owned device", err)
	}
	var route contracts.ProxyRoute
	if _, err := f.n.DB.GetInWorkspace(t.Context(), "proxy_route", second.RouteID, "w", &route); err != nil {
		t.Fatal(err)
	}
	route.RouteID, route.ResourceID, route.State, route.ProofRef = "replacement-route", "replacement-resource", "planned", ""
	resource := contracts.ResourceClosure{ResourceID: route.ResourceID, Kind: "proxy_route", OwnerScope: "manual", OwnerID: second.SessionID, DeviceID: second.DeviceID, Critical: true, Status: "pending"}
	if err := f.n.ClaimProxyRoute(t.Context(), second, route, resource); err == nil || err.Error() != "ANDROID_CAPTURE_CLEANUP_REQUIRED" {
		t.Fatal("other session changed route while VPN owned the device", err)
	}
	var missing contracts.ProxyRoute
	if _, err := f.n.DB.Get(t.Context(), "proxy_route", route.RouteID, &missing); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("rejected route was claimed", missing, err)
	}
}
