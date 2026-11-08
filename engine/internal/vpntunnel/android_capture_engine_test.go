package vpntunnel_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
)

type captureEngineRoute struct{}

func (captureEngineRoute) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return proxyroute.DirectPlan(), nil
}
func (captureEngineRoute) OpenProxyRoute(_ context.Context, route contracts.ProxyRoute) (string, error) {
	return proxyroute.Proof("fixture-route-ready", route), nil
}
func (captureEngineRoute) CloseProxyRoute(_ context.Context, route contracts.ProxyRoute, _ contracts.Device, _ func() error) (string, error) {
	return proxyroute.Proof("fixture-route-closed", route), nil
}
func (captureEngineRoute) ConfirmProxyRouteAbsent(_ context.Context, route contracts.ProxyRoute) (string, error) {
	return proxyroute.Proof("fixture-route-absent", route), nil
}
func (captureEngineRoute) VerifyProxyRoute(context.Context, contracts.ProxyRoute) error { return nil }

// Only the native carrier is substituted here. The event itself comes from
// production vpntunnel on actual TCP socket EOF, not an invented adapter fact.
type captureEngineAdapter struct {
	raw    string
	result contracts.NativeNetworkCaptureResult
}

func (a *captureEngineAdapter) NetworkCapturePrepare(_ context.Context, _ contracts.Device, q contracts.NativeNetworkCapturePrepareRequest) (contracts.NativeNetworkCaptureResult, error) {
	uid := int64(10101)
	a.result = contracts.NativeNetworkCaptureResult{ProtocolVersion: q.ProtocolVersion, DeviceID: q.Owner.DeviceID, PreparationID: q.Owner.PreparationID, NetworkSessionID: q.Owner.NetworkSessionID, RouteID: q.Owner.RouteID, CaptureID: q.Owner.CaptureID, Generation: q.Owner.Generation, PlanHash: digest.Hash([]byte(q.Owner.CaptureID)), ProxyAddress: q.ProxyAddress, DnsAddress: q.DnsAddress, UnderlyingNetworkHandle: q.UnderlyingNetworkHandle, Platform: q.Platform, ActualApps: []contracts.NativeNetworkCaptureApp{{AppID: q.AppIDs[0], Uid: &uid}}, State: "prepared", EventHighWatermark: "0", Operation: contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "prepare", State: "completed"}}
	return a.result, nil
}
func (a *captureEngineAdapter) NetworkCaptureConsent(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	a.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "consent", State: "completed"}
	return a.result, nil
}
func (a *captureEngineAdapter) NetworkCaptureStart(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	a.result.State, a.result.EventHighWatermark = "active", "1"
	a.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "start", State: "completed"}
	return a.result, nil
}
func (a *captureEngineAdapter) NetworkCaptureStatus(context.Context, contracts.Device, providers.NetworkCapturePlan, contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	return a.result, nil
}
func (a *captureEngineAdapter) NetworkCaptureStop(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStopRequest) (contracts.NativeNetworkCaptureResult, error) {
	a.result.State, a.result.TunClosed, a.result.ProducersRetired = "closed", true, true
	a.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: "stop", State: "completed"}
	return a.result, nil
}
func (a *captureEngineAdapter) NetworkCaptureEvents(_ context.Context, _ contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	events := []contracts.NativeNetworkCaptureEvent{}
	if q.After == "0" {
		events = append(events, contracts.NativeNetworkCaptureEvent{Sequence: "1", EventJson: a.raw, Sha256: digest.Hash([]byte(a.raw))})
	}
	return contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, EventHighWatermark: "1", NextAfter: "1", Events: events}, nil
}

func TestAndroidCaptureRealSocketEOFProducerPersistsGapEvenAfterResourceClosure(t *testing.T) {
	// Native transport produces an actual failure by reading a real accepted
	// TCP socket after its peer closes. No device or shared Engine is used.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	packets, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	facts := make(chan vpntunnel.Event, 1)
	tunnel, err := vpntunnel.New(t.Context(), packets, vpntunnel.Config{OpenTCP: func(context.Context, vpntunnel.TCPDestination) (net.Conn, error) {
		return nil, errors.New("no TCP flow dispatched")
	}, DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event vpntunnel.Event) error { facts <- event; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Stop()
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := tunnel.Wait(ctx); err == nil || !tunnel.Retired() {
		t.Fatal("actual packet socket failure not confirmed", err)
	}
	var fact vpntunnel.Event
	select {
	case fact = <-facts:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if fact.Kind != "tun_io_failed" || fact.Error == "" {
		t.Fatal("missing actual producer fact", fact)
	}
	raw, err := json.Marshal(fact)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &captureEngineAdapter{raw: string(raw)}
	root := t.TempDir()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	defer n.Close()
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": captureEngineRoute{}}, "fixture-engine", n.ClaimProxyRoute, n.VerifyProxyListener)
	p := authz.Principal{ID: "principal", Kind: "cli", Workspaces: []string{"w"}, Scopes: []string{"view", "network.manual"}}
	d := contracts.Device{DeviceID: "android", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:fixture", DebugTarget: "fixture", BootIdentity: "boot", ConnectionGeneration: "connection", PreparationID: "prepared", SessionID: "ui", Presence: contracts.DevicePresence{Status: "present"}}
	ws := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.fixture.app"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	prep := contracts.PreparationRecord{PreparationID: "prepared", WorkspaceID: "w", DeviceID: "android", State: "completed", CandidateDevice: d}
	if err := db.Batch(t.Context(), []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: ws}, {Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: "prepared", Workspace: "w", Value: prep}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	session, err := n.Open(t.Context(), contracts.NetworkSession{WorkspaceID: "w", DeviceID: d.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: p.ID}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []contracts.NetworkRule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(t.Context(), "w", session.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 19480}); err != nil {
		t.Fatal(err)
	}
	if err := n.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: adapter, EngineInstance: "fixture-engine"}); err != nil {
		t.Fatal(err)
	}
	c, err := n.AndroidCapture.Prepare(t.Context(), p, "w", session.SessionID, "prepare", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
	if err != nil {
		t.Fatal(err)
	}
	c, err = n.AndroidCapture.Start(t.Context(), p, "w", c.CaptureID, "start")
	if err != nil || c.EventAfter != "1" {
		t.Fatal(c, err)
	}
	flows, err := n.BindingFlows(t.Context(), "w", c.BindingID)
	if err != nil || len(flows) != 0 {
		t.Fatal("fixture unexpectedly decoded an HTTP flow", flows, err)
	}
	assertGap := func() {
		t.Helper()
		seq, err := db.Seq(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		high, _ := strconv.ParseInt(seq, 10, 64)
		gap, err := db.NetworkCaptureGap(t.Context(), "w", c.BindingID, 0, high)
		if err != nil || !gap {
			t.Fatal("empty Flow set falsely proved absence despite actual native failure", gap, err)
		}
		foreign, err := db.NetworkCaptureGap(t.Context(), "foreign", c.BindingID, 0, high)
		if err != nil || foreign {
			t.Fatal("capture gap leaked workspace", foreign, err)
		}
	}
	assertGap()
	c, err = n.AndroidCapture.Stop(t.Context(), p, "w", c.CaptureID, "stop", 0)
	if err != nil || c.State != "closed" || c.ProofRef == "" {
		t.Fatal(c, err)
	}
	assertGap()
	var persisted contracts.NativeNetworkCaptureEvent
	if _, err := db.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":1", "w", &persisted); err != nil || persisted.EventJson != string(raw) || persisted.Sha256 != digest.Hash(raw) {
		t.Fatal("actual producer bytes changed", persisted, err)
	}
	if err := n.CloseSession(t.Context(), "w", session.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	assertGap()
	if _, err := db.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":1", "w", &persisted); err != nil || persisted.EventJson != string(raw) {
		t.Fatal("reopen lost native bytes", persisted, err)
	}
}
