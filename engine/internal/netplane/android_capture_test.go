package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

// The HTTP boundary is the prepared Android agent. Listeners, routes, carrier
// registry, protocol validation, intent CAS and SQLite reopening are production.
type androidCaptureNativeFixture struct {
	mu             sync.Mutex
	results        map[string]contracts.NativeNetworkCaptureResult
	operations     map[string]contracts.NativeNetworkCaptureOperation
	events         []contracts.NativeNetworkCaptureEvent
	calls          map[string]int
	lostPrepare    bool
	lostStart      bool
	lostStop       bool
	grantedConsent bool
	unknownStatus  bool
	badEvents      bool
	offline        map[string]bool
	resultError    string
	before         func(string, any)
	stopTimeout    int64
	prepareGate    chan struct{}
	routingDNS     string
	routingHandle  string
	routingError   bool
}

func newAndroidCaptureNative() *androidCaptureNativeFixture {
	texts := []string{"{\"kind\":\"vpn_started\", \"detail\":\"原始 UTF-8\"}", "{ \"kind\": \"tun_closed\" }", "{\"kind\":\"producers_retired\"}"}
	f := &androidCaptureNativeFixture{results: map[string]contracts.NativeNetworkCaptureResult{}, operations: map[string]contracts.NativeNetworkCaptureOperation{}, calls: map[string]int{}, offline: map[string]bool{}}
	for i, raw := range texts {
		f.events = append(f.events, contracts.NativeNetworkCaptureEvent{Sequence: strconv.Itoa(i + 1), EventJson: raw, Sha256: digest.Hash([]byte(raw))})
	}
	return f
}

func (f *androidCaptureNativeFixture) serve(t *testing.T, w http.ResponseWriter, req *http.Request) {
	t.Helper()
	kind := strings.TrimPrefix(req.URL.Path, "/v2/network-capture/")
	if kind == "routing" {
		var q contracts.NativeNetworkCaptureRoutingRequest
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		f.mu.Lock()
		f.calls[kind]++
		before, fail, dns, handle := f.before, f.routingError, f.routingDNS, f.routingHandle
		f.mu.Unlock()
		if before != nil {
			before(kind, q)
		}
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if dns == "" {
			dns = "192.0.2.53:53"
		}
		if handle == "" {
			handle = "12345"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(contracts.NativeNetworkCaptureRoutingResult{DeviceID: q.DeviceID, PreparationID: q.PreparationID, DnsAddress: dns, UnderlyingNetworkHandle: handle})
		return
	}
	var q struct {
		ProtocolVersion string                              `json:"protocolVersion"`
		Owner           contracts.NativeNetworkCaptureOwner `json:"owner"`
		RequestID       string                              `json:"requestId"`
		AppIDs          []string                            `json:"appIds"`
		ProxyAddress    string                              `json:"proxyAddress"`
		DnsAddress      string                              `json:"dnsAddress"`
		Underlying      string                              `json:"underlyingNetworkHandle"`
		PlanHash        string                              `json:"planHash"`
		TimeoutMs       int64                               `json:"timeoutMs"`
		After           string                              `json:"after"`
		Limit           int64                               `json:"limit"`
	}
	if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
		t.Error(err)
		return
	}
	f.mu.Lock()
	f.calls[kind]++
	before, gate := f.before, f.prepareGate
	f.mu.Unlock()
	if before != nil {
		before(kind, q)
	}
	if kind == "prepare" && gate != nil {
		select {
		case <-gate:
		case <-req.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind == "status" && f.offline[q.Owner.CaptureID] {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	r := f.results[q.Owner.CaptureID]
	lost := false
	switch kind {
	case "prepare":
		r = contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: q.Owner.DeviceID, PreparationID: q.Owner.PreparationID, NetworkSessionID: q.Owner.NetworkSessionID, RouteID: q.Owner.RouteID, CaptureID: q.Owner.CaptureID, Generation: q.Owner.Generation, State: "consent_required", Permission: "required", PlanHash: captureHash(q), ProxyAddress: q.ProxyAddress, DnsAddress: q.DnsAddress, UnderlyingNetworkHandle: q.Underlying, EventHighWatermark: "0", ActualApps: []contracts.NativeNetworkCaptureApp{}, Platform: "android", SystemConsent: &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "pending"}}
		for i, app := range q.AppIDs {
			uid := int64(10100 + i)
			r.ActualApps = append(r.ActualApps, contracts.NativeNetworkCaptureApp{AppID: app, Uid: &uid})
		}
		if f.grantedConsent {
			r.State, r.Permission = "prepared", "granted"
			r.SystemConsent = &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "granted"}
		}
		lost, f.lostPrepare = f.lostPrepare, false
	case "consent":
		r.State, r.Permission = "prepared", "granted"
		r.SystemConsent = &contracts.CaptureSystemConsent{RequestID: q.RequestID, State: "granted"}
	case "start":
		r.State, r.EventHighWatermark = "active", "1"
		r.AppScopeApplied = true
		lost, f.lostStart = f.lostStart, false
	case "stop":
		f.stopTimeout = q.TimeoutMs
		r.State, r.TunClosed, r.ProducersRetired, r.EventHighWatermark = "closed", true, true, "3"
		r.Error = f.resultError
		lost, f.lostStop = f.lostStop, false
	case "status":
		if f.unknownStatus {
			r = contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: q.Owner.DeviceID, PreparationID: q.Owner.PreparationID, NetworkSessionID: q.Owner.NetworkSessionID, RouteID: q.Owner.RouteID, CaptureID: q.Owner.CaptureID, Generation: q.Owner.Generation, State: "unknown", ActualApps: []contracts.NativeNetworkCaptureApp{}, EventHighWatermark: "0", Platform: "android", Permission: "unknown"}
		} else {
			r.Operation = f.operations[q.RequestID]
		}
	case "events":
		after, _ := strconv.Atoi(q.After)
		high, _ := strconv.Atoi(r.EventHighWatermark)
		end := min(high, after+int(q.Limit))
		page := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, EventHighWatermark: r.EventHighWatermark, Events: append([]contracts.NativeNetworkCaptureEvent{}, f.events[after:end]...), NextAfter: strconv.Itoa(end)}
		if f.badEvents && len(page.Events) > 0 {
			page.Events[0].Sha256 = strings.Repeat("0", 64)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
		return
	default:
		t.Errorf("unexpected native method %q", req.URL.Path)
		w.WriteHeader(404)
		return
	}
	if kind != "status" {
		r.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: kind, State: "completed"}
		f.operations[q.RequestID] = r.Operation
		f.results[q.Owner.CaptureID] = r
	}
	if lost {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(r)
}

func (f *androidCaptureNativeFixture) timeout() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopTimeout
}

func (f *androidCaptureNativeFixture) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind]
}

type androidCaptureFixture struct {
	n        *Netplane
	p        authz.Principal
	device   contracts.Device
	session  Session
	native   *androidCaptureNativeFixture
	adapter  providers.NetworkCaptureAdapter
	registry *providers.AgentRegistry
	agent    *providers.Agent
	route    *directRouteProbe
	root     string
	stores   []*store.Store
}

func androidCaptureNet(t *testing.T) *androidCaptureFixture {
	t.Helper()
	f := &androidCaptureFixture{root: t.TempDir(), native: newAndroidCaptureNative(), route: &directRouteProbe{}}
	db, err := store.Open(f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.stores = append(f.stores, db)
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	f.n = New(db, ev)
	f.n.drain = 20 * time.Millisecond
	f.p = authz.Principal{ID: "capture-principal", Kind: "cli", Scopes: []string{"view", "network.manual"}, Workspaces: []string{"w"}}
	f.device = contracts.Device{DeviceID: "android-fixture", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:fixture", DebugTarget: "fixture-carrier", PreparationID: "prepared", BootIdentity: "boot", ConnectionGeneration: "connection", SessionID: "ui", Epoch: "epoch", Presence: contracts.DevicePresence{Status: "present"}, Readiness: map[string]contracts.Readiness{}, Capabilities: map[string]contracts.Capability{}}
	ctx := context.Background()
	ws := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.fixture.app"}, AllowedApps: map[string][]string{"android": {"dev.fixture.second"}}, Policy: map[string]any{}, Evidence: map[string]any{}}
	prep := contracts.PreparationRecord{PreparationID: "prepared", WorkspaceID: "w", DeviceID: f.device.DeviceID, Kind: "native", State: "completed", CandidateDevice: f.device}
	if err := db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: ws}, {Kind: "device", ID: f.device.DeviceID, Value: f.device}, {Kind: "preparation", ID: "prepared", Workspace: "w", Value: prep}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	f.n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": f.route}, "capture-engine", f.n.ClaimProxyRoute, f.n.VerifyProxyListener)
	s, err := f.n.Open(ctx, Session{WorkspaceID: "w", DeviceID: f.device.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: f.p.ID}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "home", Path: "/home", Action: "mock", Status: 200, Body: "capture-listener"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.PrepareProxyRoute(ctx, "w", s.SessionID, f.device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 19380}); err != nil {
		t.Fatal(err)
	}
	f.session = capturedSession(t, f.n, s.SessionID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { f.native.serve(t, w, req) }))
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry()
	if err := registry.Bind(f.device, agent); err != nil {
		t.Fatal(err)
	}
	f.adapter = android.New("must-not-run-adb", registry)
	f.registry, f.agent = registry, agent
	if err := f.n.ConfigureAndroidCapture(AndroidCaptureConfig{Adapter: f.adapter, EngineInstance: "capture-engine"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.native.mu.Lock()
		f.native.unknownStatus, f.native.badEvents = false, false
		f.native.before = nil
		f.native.offline = map[string]bool{}
		f.native.mu.Unlock()
		_ = f.n.Close()
		for _, db := range f.stores {
			_ = db.Close()
		}
		_ = agent.Close(context.Background())
		server.Close()
	})
	return f
}

func (f *androidCaptureFixture) prepare(t *testing.T, request string) contracts.AndroidNetworkCapture {
	t.Helper()
	c, err := f.n.AndroidCapture.Prepare(context.Background(), f.p, "w", f.session.SessionID, request, []string{"dev.fixture.second", "dev.fixture.app"}, "192.0.2.53:53", "12345")
	if err != nil {
		t.Fatal(c, err)
	}
	return c
}

func (f *androidCaptureFixture) running(t *testing.T) contracts.AndroidNetworkCapture {
	t.Helper()
	c := f.prepare(t, "prepare")
	c, err := f.n.AndroidCapture.Consent(context.Background(), f.p, "w", c.CaptureID, "consent")
	if err != nil {
		t.Fatal(c, err)
	}
	c, err = f.n.AndroidCapture.Start(context.Background(), f.p, "w", c.CaptureID, "start")
	if err != nil || c.State != "running" || c.EventAfter != "1" {
		t.Fatal(c, err)
	}
	return c
}

func (f *androidCaptureFixture) reopen(t *testing.T) {
	t.Helper()
	// Simulated owner crash: close only its sockets and SQLite, never the
	// capture service or route. No shared Engine, native device or runtime.
	f.n.mu.Lock()
	listeners := []*listener{}
	for _, l := range f.n.listeners {
		listeners = append(listeners, l)
	}
	f.n.mu.Unlock()
	for _, l := range listeners {
		for _, endpoint := range l.endpoints {
			_ = endpoint.net.Close()
			_ = endpoint.server.Close()
		}
		_ = l.net.Close()
		_ = l.server.Close()
	}
	quarantine := f.n.DB.DispatchError()
	if err := f.n.DB.Close(); err != nil && (quarantine == nil || err.Error() != quarantine.Error()) {
		t.Fatal(err)
	}
	db, err := store.Open(f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.stores = append(f.stores, db)
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	f.n = New(db, ev)
	if err := f.n.ConfigureAndroidCapture(AndroidCaptureConfig{Adapter: f.adapter, EngineInstance: "reopened-engine"}); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidCaptureHTTPIntentBeforeDispatchAndExactJournalClosure(t *testing.T) {
	f := androidCaptureNet(t)
	f.native.before = func(kind string, _ any) {
		if kind == "events" || kind == "status" {
			return
		}
		rows, err := f.n.DB.List(context.Background(), "android_capture", "w")
		if err != nil || len(rows) != 1 {
			t.Error("native dispatch preceded intent", err, len(rows))
			return
		}
		var r androidCaptureRecord
		_ = contracts.DecodeJSON(rows[0], &r)
		var c contracts.ResourceClosure
		_, err = f.n.DB.Get(context.Background(), "closure", r.Capture.ResourceID, &c)
		if err != nil || c.Status == "closed" || r.LastKind != kind || !r.Pending {
			t.Error("native dispatch preceded closure and operation CAS", r, c, err)
		}
		var q androidCaptureRequest
		if _, err := f.n.DB.Get(context.Background(), "android_capture_request", captureRequestKey(f.p.ID, "w", r.LastRequestID), &q); err != nil || q.CaptureID != r.Capture.CaptureID || q.Kind != kind {
			t.Error("request intent absent", q, err)
		}
	}
	c := f.running(t)
	if c.NativeResult.PlanHash == "" || len(c.NativeResult.ActualApps) != 2 || c.NativeResult.ProxyAddress != "127.0.0.1:19380" || c.NativeResult.DnsAddress != "192.0.2.53:53" || c.NativeResult.UnderlyingNetworkHandle != "12345" {
		t.Fatal("native facts not retained", c)
	}
	if _, err := f.n.Borrow(context.Background(), "w", f.session.SessionID, f.device.DeviceID, "run"); err == nil || err.Error() != "ANDROID_CAPTURE_CLEANUP_REQUIRED" {
		t.Fatal("borrow inherited active VPN", err)
	}
	c, err := f.n.AndroidCapture.Stop(context.Background(), f.p, "w", c.CaptureID, "stop", 9876)
	if err != nil || c.State != "closed" || c.ProofRef == "" || c.EventAfter != "3" || c.StopIntent.TimeoutMs != 9876 {
		t.Fatal(c, err)
	}
	if err := contracts.Validate("AndroidNetworkCapture", c); err != nil {
		t.Fatal(err)
	}
	for _, original := range f.native.events {
		var stored contracts.NativeNetworkCaptureEvent
		if _, err := f.n.DB.GetInWorkspace(context.Background(), "android_capture_event", c.CaptureID+":"+original.Sequence, "w", &stored); err != nil || stored != original {
			t.Fatal("journal bytes altered", stored, original, err)
		}
	}
	var owner androidCaptureOwner
	_, _ = f.n.DB.Get(context.Background(), "android_capture_owner", f.device.DeviceID, &owner)
	if owner.CaptureID != "" || owner.WorkspaceID != "" {
		t.Fatal("closed proof did not release indexed owner", owner)
	}
	before := f.native.count("stop")
	if _, err := f.n.AndroidCapture.Stop(context.Background(), f.p, "w", c.CaptureID, "stop", 9876); err != nil || f.native.count("stop") != before {
		t.Fatal("same stop replayed", err)
	}
	if err := f.n.CloseSession(context.Background(), "w", f.session.SessionID); err != nil || f.route.closes.Load() != 1 {
		t.Fatal("normal listener/route close blocked after proof", err)
	}
}

func TestAndroidCaptureLostPrepareReopenOnlyOriginalStatusNoReplay(t *testing.T) {
	f := androidCaptureNet(t)
	f.native.mu.Lock()
	f.native.lostPrepare = true
	f.native.mu.Unlock()
	c, err := f.n.AndroidCapture.Prepare(context.Background(), f.p, "w", f.session.SessionID, "lost-prepare", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
	if err == nil || c.CaptureID == "" || c.State != "unresolved" || c.NativeResult.PlanHash != "" {
		t.Fatal(c, err)
	}
	if _, err := f.n.AndroidCapture.Prepare(context.Background(), f.p, "w", f.session.SessionID, "lost-prepare", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345"); err != nil || f.native.count("prepare") != 1 {
		t.Fatal("lost prepare re-dispatched", err)
	}
	f.reopen(t)
	recovered, err := f.n.AndroidCapture.RecoverReadOnly(context.Background())
	if err != nil || len(recovered) != 1 || recovered[0].State != "consent_required" || recovered[0].NativeResult.PlanHash == "" || f.native.count("prepare") != 1 || f.native.count("status") != 1 || f.native.count("stop") != 0 {
		t.Fatal("recovery mutated native or lost frozen plan", recovered, err)
	}
	if _, err := f.n.AndroidCapture.Status(context.Background(), f.p, "w", c.CaptureID, "invented-original"); err == nil || f.native.count("status") != 1 {
		t.Fatal("unadmitted original ID reached native", err)
	}
}

func TestAndroidCaptureJournalGapRetainsOwnerAndRetriesReadsOnlyAfterReopen(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.running(t)
	f.native.mu.Lock()
	f.native.badEvents = true
	f.native.mu.Unlock()
	c, err := f.n.AndroidCapture.Stop(context.Background(), f.p, "w", c.CaptureID, "stop-gap", 23)
	if err == nil || c.State == "closed" || c.EventAfter != "1" || c.EventHigh != "3" || c.ProofRef != "" {
		t.Fatal("journal gap fabricated closure", c, err)
	}
	var closure contracts.ResourceClosure
	_, _ = f.n.DB.Get(context.Background(), "closure", c.ResourceID, &closure)
	if closure.Status == "closed" || closure.ProofRef != "" {
		t.Fatal(closure)
	}
	var missing contracts.NativeNetworkCaptureEvent
	if _, err := f.n.DB.Get(context.Background(), "android_capture_event", c.CaptureID+":2", &missing); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("partial bad page committed", missing, err)
	}
	if err := f.n.CloseSession(context.Background(), "w", f.session.SessionID); err == nil || f.route.closes.Load() != 0 || f.native.count("stop") != 1 {
		t.Fatal("close ignored journal gap or resent stop", err)
	}
	if body := sessionBody(t, f.n, f.session); body != "capture-listener" {
		t.Fatal("listener retired before capture journal", body)
	}
	f.reopen(t)
	f.native.mu.Lock()
	f.native.badEvents = false
	f.native.mu.Unlock()
	got, err := f.n.AndroidCapture.RecoverReadOnly(context.Background())
	if err != nil || len(got) != 1 || got[0].State != "closed" || got[0].EventAfter != "3" || got[0].ProofRef == "" || f.native.count("stop") != 1 {
		t.Fatal("reopen did not finish exact journal through reads", got, err)
	}
}

func TestAndroidCaptureCloseWithoutDeadlinePersistsZeroStopExactlyOnce(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.running(t)
	f.native.mu.Lock()
	f.native.lostStop, f.native.unknownStatus = true, true
	f.native.mu.Unlock()
	if err := f.n.CloseSession(context.Background(), "w", f.session.SessionID); err == nil {
		t.Fatal("lost stop reply claimed closed")
	}
	r, _, err := f.n.AndroidCapture.record(context.Background(), "w", c.CaptureID)
	if err != nil || r.Capture.StopIntent.RequestID == "" || r.Capture.StopIntent.TimeoutMs != 0 || f.native.count("stop") != 1 || f.native.timeout() != 0 || f.route.closes.Load() != 0 {
		t.Fatal("close did not freeze zero budget", r, err)
	}
	for range 2 {
		if err := f.n.CloseSession(context.Background(), "w", f.session.SessionID); err == nil || f.native.count("stop") != 1 || f.route.closes.Load() != 0 {
			t.Fatal("unknown stop resent or released", err)
		}
	}
	f.native.mu.Lock()
	f.native.unknownStatus = false
	f.native.mu.Unlock()
	if err := f.n.CloseSession(context.Background(), "w", f.session.SessionID); err != nil || f.native.count("stop") != 1 || f.route.closes.Load() != 1 {
		t.Fatal("status/events did not finish close", err)
	}
}

func TestAndroidCaptureForeignScopeAndRequestConflictsNeverDispatch(t *testing.T) {
	f := androidCaptureNet(t)
	c := f.prepare(t, "prepare")
	foreign := f.p
	foreign.ID = "neighbor-principal"
	view := f.p
	view.Scopes = []string{"view"}
	if _, err := f.n.AndroidCapture.Status(context.Background(), view, "w", c.CaptureID, "prepare"); err != nil {
		t.Fatal("view status demanded mutation permission", err)
	}
	before := f.native.count("status")
	for _, call := range []func() error{
		func() error {
			_, e := f.n.AndroidCapture.Status(context.Background(), foreign, "w", c.CaptureID, "prepare")
			return e
		},
		func() error {
			_, e := f.n.AndroidCapture.Status(context.Background(), f.p, "foreign-ws", c.CaptureID, "prepare")
			return e
		},
		func() error {
			_, e := f.n.AndroidCapture.Events(context.Background(), foreign, "w", c.CaptureID, 100)
			return e
		},
		func() error {
			_, e := f.n.AndroidCapture.Stop(context.Background(), foreign, "w", c.CaptureID, "foreign-stop", 0)
			return e
		},
		func() error {
			_, e := f.n.AndroidCapture.Prepare(context.Background(), f.p, "w", f.session.SessionID, "prepare", []string{"dev.foreign.app"}, "192.0.2.53:53", "12345")
			return e
		},
	} {
		if err := call(); err == nil {
			t.Fatal("foreign ownership or conflicting intent admitted")
		}
	}
	if f.native.count("prepare") != 1 || f.native.count("status") != before || f.native.count("stop") != 0 || f.native.count("events") != 0 {
		t.Fatal("denied action reached native", f.native.calls)
	}
}

func TestAndroidCaptureConcurrentSessionsCannotStealDeviceOwner(t *testing.T) {
	f := androidCaptureNet(t)
	ctx := context.Background()
	second, err := f.n.Open(ctx, Session{WorkspaceID: "w", DeviceID: f.device.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: f.p.ID}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.PrepareProxyRoute(ctx, "w", second.SessionID, f.device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 19381}); err != nil {
		t.Fatal(err)
	}
	f.native.prepareGate = make(chan struct{})
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i, session := range []string{f.session.SessionID, second.SessionID} {
		wg.Add(1)
		go func(i int, session string) {
			defer wg.Done()
			<-start
			_, err := f.n.AndroidCapture.Prepare(ctx, f.p, "w", session, "race-"+strconv.Itoa(i), []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
			results <- err
		}(i, session)
	}
	close(start)
	// The loser completes while the winning native call is still blocked,
	// proving the durable claim precedes I/O and is not a process-only gate.
	if err := <-results; err == nil || err.Error() != "ANDROID_CAPTURE_DEVICE_BUSY" {
		t.Fatal("concurrent session stole owner", err)
	}
	close(f.native.prepareGate)
	wg.Wait()
	if err := <-results; err != nil || f.native.count("prepare") != 1 {
		t.Fatal(err, f.native.count("prepare"))
	}
}

func TestAndroidCapturePageValidationExactBytesAndContiguousCursor(t *testing.T) {
	owner := contracts.NativeNetworkCaptureOwner{DeviceID: "d", PreparationID: "p", NetworkSessionID: "n", RouteID: "r", CaptureID: "c", Generation: "g"}
	q := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: owner, After: "0", Limit: 100}
	f := newAndroidCaptureNative()
	good := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: q.ProtocolVersion, Owner: owner, Events: append([]contracts.NativeNetworkCaptureEvent{}, f.events...), NextAfter: "3", EventHighWatermark: "3"}
	if err := validateCapturePage(q, good); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*contracts.NativeNetworkCaptureEventsResult){
		func(p *contracts.NativeNetworkCaptureEventsResult) { p.Events[0].Sequence = "2" },
		func(p *contracts.NativeNetworkCaptureEventsResult) { p.Events[0].EventJson += " " },
		func(p *contracts.NativeNetworkCaptureEventsResult) {
			p.Events[0].EventJson = string([]byte{0xff})
			p.Events[0].Sha256 = digest.Hash([]byte(p.Events[0].EventJson))
		},
		func(p *contracts.NativeNetworkCaptureEventsResult) { p.NextAfter = "2" },
		func(p *contracts.NativeNetworkCaptureEventsResult) { p.Owner.Generation = "foreign" },
	} {
		copy := good
		copy.Events = append([]contracts.NativeNetworkCaptureEvent{}, good.Events...)
		mutate(&copy)
		if err := validateCapturePage(q, copy); err == nil || reflect.DeepEqual(copy, good) {
			t.Fatal("accepted altered native journal", copy, err)
		}
	}
}
