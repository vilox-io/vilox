package devicehostroute_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	route "dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

type carrier struct {
	mu                   sync.Mutex
	active               map[string]route.Binding
	listeners            map[string]net.Listener
	opens, closes, reads atomic.Int32
	plan                 func()
	opening              func(context.Context, route.Binding) error
	closing              func(context.Context, route.Binding) error
	tcp                  bool
}

func (p *carrier) HostRoutePorts(context.Context, contracts.Device) (map[int]bool, error) {
	return map[int]bool{}, nil
}
func (p *carrier) PlanHostRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	if p.plan != nil {
		p.plan()
	}
	return map[string]string{"carrier": "isolated-test"}, nil
}
func (p *carrier) OpenHostRoute(ctx context.Context, r route.Binding) (string, error) {
	p.opens.Add(1)
	if p.opening != nil {
		if err := p.opening(ctx, r); err != nil {
			return "", err
		}
	}
	return p.install(r)
}
func (p *carrier) install(r route.Binding) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = map[string]route.Binding{}
		p.listeners = map[string]net.Listener{}
	}
	if _, ok := p.active[r.DeviceAddress]; ok {
		return "", route.Reject("TEST_MAPPING_BUSY")
	}
	if p.tcp && r.Kind == "reverse" {
		listener, err := net.Listen("tcp", r.DeviceAddress)
		if err != nil {
			return "", err
		}
		p.listeners[r.DeviceAddress] = listener
		go func() {
			for {
				down, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer down.Close()
					up, err := net.Dial("tcp", r.HostAddress)
					if err != nil {
						return
					}
					defer up.Close()
					done := make(chan struct{})
					go func() { io.Copy(up, down); close(done) }()
					io.Copy(down, up)
				}()
			}
		}()
	}
	p.active[r.DeviceAddress] = r
	return route.Proof("test-carrier-ready", r), nil
}
func (p *carrier) remove(r route.Binding) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if listener := p.listeners[r.DeviceAddress]; listener != nil {
		listener.Close()
		delete(p.listeners, r.DeviceAddress)
	}
	delete(p.active, r.DeviceAddress)
}
func (p *carrier) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, listener := range p.listeners {
		listener.Close()
	}
	p.active = map[string]route.Binding{}
}
func (p *carrier) CloseHostRoute(ctx context.Context, r route.Binding) (string, error) {
	p.closes.Add(1)
	if p.closing != nil {
		if err := p.closing(ctx, r); err != nil {
			return "", err
		}
	}
	p.remove(r)
	return route.Proof("test-carrier-absent", r), nil
}
func (p *carrier) VerifyHostRoute(_ context.Context, r route.Binding) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	current, ok := p.active[r.DeviceAddress]
	if !ok || current.RouteID != r.RouteID || current.HostAddress != r.HostAddress {
		return errors.New("TEST_MAPPING_NOT_OWNED")
	}
	return nil
}
func (p *carrier) ConfirmHostRouteAbsent(_ context.Context, r route.Binding) (string, error) {
	p.reads.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.active[r.DeviceAddress]; ok {
		return "", errors.New("TEST_MAPPING_STILL_PRESENT")
	}
	return route.Proof("test-carrier-absent-readonly", r), nil
}

func freePort(t *testing.T) int64 {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := int64(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	return port
}
func fixture(t *testing.T) (*route.Manager, *store.Store, *carrier, string, contracts.Device) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "owned-host-service") }))
	t.Cleanup(server.Close)
	device := contracts.Device{DeviceID: "phone", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:hardware", DebugTarget: "usb-selected", BootIdentity: "boot", ConnectionGeneration: "connection"}
	for _, ws := range []string{"w", "neighbor"} {
		if err := db.Put(context.Background(), "workspace", ws, ws, contracts.Workspace{WorkspaceID: ws, BackendOrigins: []string{server.URL}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Put(context.Background(), "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	p := &carrier{}
	t.Cleanup(p.stop)
	m, err := route.New(db, map[string]route.Adapter{"android": p, "harmony": p, "ios": p}, "engine")
	if err != nil {
		t.Fatal(err)
	}
	return m, db, p, server.URL, device
}
func request(t *testing.T, origin string) route.Request {
	return route.Request{RouteID: "service-route", DeviceID: "phone", HostOrigin: origin, Kind: "reverse", DevicePort: freePort(t)}
}
func closure(t *testing.T, db *store.Store, r contracts.HostServiceRoute) contracts.ResourceClosure {
	t.Helper()
	var c contracts.ResourceClosure
	if _, err := db.Get(context.Background(), "closure", r.ResourceID, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOwnedRouteUsesRealSocketAndClosesExactlyItsCarrier(t *testing.T) {
	m, db, p, origin, _ := fixture(t)
	p.tcp = true
	q := request(t, origin)
	p.opening = func(_ context.Context, b route.Binding) error {
		var persisted contracts.HostServiceRoute
		if _, err := db.Get(context.Background(), "host_service_route", b.RouteID, &persisted); err != nil {
			t.Fatal(err)
		}
		if c := closure(t, db, persisted); persisted.State != "planned" || c.Status != "pending" || c.OwnerID != b.RouteID {
			t.Fatal(persisted, c)
		}
		return nil
	}
	r, err := m.Create(context.Background(), "w", q)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(r.DeviceOrigin + "/actual")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "owned-host-service" {
		t.Fatal(string(body), err)
	}
	if r.State != "ready" || r.ProofRef == "" || r.HostOrigin != origin || p.opens.Load() != 1 {
		t.Fatal(r)
	}
	if closed, err := m.Close(context.Background(), "w", r.RouteID); err != nil || closed.State != "closed" || closure(t, db, closed).Status != "closed" {
		t.Fatal(closed, err)
	}
	if _, err := net.Dial("tcp", r.DeviceAddress); err == nil {
		t.Fatal("closed route still has a listener")
	}
	if _, err := m.Close(context.Background(), "w", r.RouteID); err != nil || p.closes.Load() != 1 {
		t.Fatal("close replay", err, p.closes.Load())
	}
}

func TestStableIDReadsOriginalPayloadAndRejectsOtherOwner(t *testing.T) {
	m, _, p, origin, _ := fixture(t)
	q := request(t, origin)
	r, err := m.Create(context.Background(), "w", q)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.Create(context.Background(), "w", q); err != nil || again.ProofRef != r.ProofRef || p.opens.Load() != 1 {
		t.Fatal(again, err)
	}
	changed := q
	changed.DevicePort++
	if _, err := m.Create(context.Background(), "w", changed); errs.CodeOf(err) != "DEVICE_ROUTE_ID_PAYLOAD_MISMATCH" {
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background(), "neighbor", q); errs.CodeOf(err) != "DEVICE_ROUTE_OWNER_MISMATCH" {
		t.Fatal(err)
	}
	if _, err := m.Get(context.Background(), "neighbor", q.RouteID); err == nil {
		t.Fatal("cross-workspace read")
	}
	if _, err := m.Close(context.Background(), "neighbor", q.RouteID); err == nil || p.closes.Load() != 0 {
		t.Fatal("cross-workspace close", err)
	}
}

func TestPreEffectRefusalClosesPlanAndUnknownCreateNeverReplays(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(strconv.FormatBool(before), func(t *testing.T) {
			m, db, p, origin, _ := fixture(t)
			q := request(t, origin)
			p.opening = func(_ context.Context, r route.Binding) error {
				if before {
					return route.Reject("TEST_PRE_EFFECT_REFUSAL")
				}
				if _, err := p.install(r); err != nil {
					return err
				}
				return errors.New("lost carrier reply")
			}
			r, err := m.Create(context.Background(), "w", q)
			if err == nil {
				t.Fatal("expected refusal")
			}
			if before && r.State != "closed" || !before && r.State != "unresolved" {
				t.Fatal(r, err)
			}
			if again, err := m.Create(context.Background(), "w", q); err != nil || again.State != r.State || p.opens.Load() != 1 {
				t.Fatal(again, err)
			}
			if !before {
				if c := closure(t, db, r); c.Status != "unresolved" {
					t.Fatal(c)
				}
				closed, err := m.Close(context.Background(), "w", q.RouteID)
				if err != nil || closed.State != "closed" || p.closes.Load() != 1 {
					t.Fatal(closed, err)
				}
			}
		})
	}
}

func TestCancellationPersistsOriginalCreateAndRetainsUnknownClose(t *testing.T) {
	m, db, p, origin, _ := fixture(t)
	q := request(t, origin)
	ctx, cancel := context.WithCancel(context.Background())
	p.opening = func(ctx context.Context, r route.Binding) error {
		if _, err := p.install(r); err != nil {
			return err
		}
		cancel()
		return ctx.Err()
	}
	r, err := m.Create(ctx, "w", q)
	if !errors.Is(err, context.Canceled) || r.State != "unresolved" || closure(t, db, r).Status != "unresolved" {
		t.Fatal(r, err)
	}
	p.closing = func(context.Context, route.Binding) error { return context.Canceled }
	r, err = m.Close(context.Background(), "w", q.RouteID)
	if err == nil || r.Operation != "close" || p.closes.Load() != 1 {
		t.Fatal(r, err)
	}
	for i := 0; i < 2; i++ {
		if _, err := m.Close(context.Background(), "w", q.RouteID); err == nil {
			t.Fatal("present unknown remove became success")
		}
	}
	if p.closes.Load() != 1 || p.reads.Load() != 2 || closure(t, db, r).Status != "unresolved" {
		t.Fatal("unknown close replay", p.closes.Load(), p.reads.Load())
	}
	p.remove(route.Binding{DeviceAddress: r.DeviceAddress})
	closed, err := m.Close(context.Background(), "w", q.RouteID)
	if err != nil || closed.State != "closed" || p.closes.Load() != 1 {
		t.Fatal(closed, err)
	}
}

func TestRecoveryPreservesPortAndNeverInheritsOldMutationAuthority(t *testing.T) {
	m, db, p, origin, _ := fixture(t)
	q := request(t, origin)
	original, err := m.Create(context.Background(), "w", q)
	if err != nil {
		t.Fatal(err)
	}
	next, err := route.New(db, map[string]route.Adapter{"android": p}, "replacement-engine")
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Recover(context.Background()); err != nil || p.opens.Load() != 1 || p.closes.Load() != 0 {
		t.Fatal(err)
	}
	if _, err := next.Close(context.Background(), "w", q.RouteID); err == nil || p.closes.Load() != 0 {
		t.Fatal("replacement removed original owner", err)
	}
	other := q
	other.RouteID = "new-owner"
	if _, err := next.Create(context.Background(), "neighbor", other); errs.CodeOf(err) != "DEVICE_ROUTE_PORT_BUSY" || db.DispatchError() != nil {
		t.Fatal(err, db.DispatchError())
	}
	p.remove(route.Binding{DeviceAddress: original.DeviceAddress})
	if closed, err := next.Close(context.Background(), "w", q.RouteID); err != nil || closed.State != "closed" {
		t.Fatal(closed, err)
	}
	if _, err := next.Create(context.Background(), "neighbor", other); err != nil {
		t.Fatal("confirmed closed port cannot be reclaimed", err)
	}
}

func TestKnownPreEffectCloseRefusalDoesNotConsumeMutationAdmission(t *testing.T) {
	m, _, p, origin, _ := fixture(t)
	q := request(t, origin)
	if _, err := m.Create(context.Background(), "w", q); err != nil {
		t.Fatal(err)
	}
	p.closing = func(context.Context, route.Binding) error { return route.Reject("TEST_CLOSE_PRECHECK_REFUSAL") }
	r, err := m.Close(context.Background(), "w", q.RouteID)
	if err == nil || r.Operation != "create" || r.ErrorCode != "DEVICE_ROUTE_CLOSE_NOT_DISPATCHED" {
		t.Fatal(r, err)
	}
	p.closing = nil
	if r, err := m.Close(context.Background(), "w", q.RouteID); err != nil || r.State != "closed" {
		t.Fatal(r, err)
	}
}

func TestPhysicalIOSRequiresAnExplicitRealLocalLANListener(t *testing.T) {
	m, db, _, _, d := fixture(t)
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var listener net.Listener
	for _, value := range addresses {
		ip, _, err := net.ParseCIDR(value.String())
		if err != nil || ip.To4() == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		listener, err = net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
		if err == nil {
			break
		}
	}
	if listener == nil {
		t.Skip("host has no bindable explicit LAN interface")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "LAN service") }))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()
	d.Platform, d.Kind, d.PlatformIdentityRef = "ios", "physical", "ios:physical:exact"
	if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	var ws contracts.Workspace
	db.Get(context.Background(), "workspace", "w", &ws)
	ws.BackendOrigins = append(ws.BackendOrigins, server.URL)
	if err := db.Put(context.Background(), "workspace", "w", "w", ws); err != nil {
		t.Fatal(err)
	}
	r, err := m.Create(context.Background(), "w", route.Request{RouteID: "physical-LAN", DeviceID: d.DeviceID, HostOrigin: server.URL, Kind: "direct"})
	if err != nil || r.DeviceOrigin != server.URL || r.State != "ready" {
		t.Fatal(r, err)
	}
	if _, err := m.Close(context.Background(), "w", r.RouteID); err != nil {
		t.Fatal(err)
	}
}

func TestDirectTopologyAndHostTLSAreActualFacts(t *testing.T) {
	m, db, p, origin, d := fixture(t)
	d.Platform = "ios"
	d.Kind = "simulator"
	d.PlatformIdentityRef = "ios:simulator:target"
	db.Put(context.Background(), "device", d.DeviceID, "", d)
	r, err := m.Create(context.Background(), "w", route.Request{RouteID: "sim", DeviceID: d.DeviceID, HostOrigin: origin, Kind: "direct"})
	if err != nil || r.DeviceOrigin != origin {
		t.Fatal(r, err)
	}
	d.Kind = "physical"
	db.Put(context.Background(), "device", d.DeviceID, "", d)
	if _, err := m.Create(context.Background(), "w", route.Request{RouteID: "physical", DeviceID: d.DeviceID, HostOrigin: origin, Kind: "direct"}); errs.CodeOf(err) != "DEVICE_ROUTE_RUNTIME_ADDRESS_MISMATCH" {
		t.Fatal(err)
	}
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tlsServer.Close()
	var ws contracts.Workspace
	db.Get(context.Background(), "workspace", "w", &ws)
	ws.BackendOrigins = append(ws.BackendOrigins, tlsServer.URL)
	db.Put(context.Background(), "workspace", "w", "w", ws)
	d.Kind = "simulator"
	db.Put(context.Background(), "device", d.DeviceID, "", d)
	before := p.opens.Load()
	if _, err := m.Create(context.Background(), "w", route.Request{RouteID: "tls", DeviceID: d.DeviceID, HostOrigin: tlsServer.URL, Kind: "direct"}); errs.CodeOf(err) != "DEVICE_ROUTE_HOST_UNAVAILABLE" || p.opens.Load() != before {
		t.Fatal("untrusted TLS accepted", err)
	}
	for _, bad := range []string{origin + "/path", strings.Replace(origin, "127.0.0.1", "localhost", 1), "http://0.0.0.0:3000", "http://user:pass@127.0.0.1:3000"} {
		ws.BackendOrigins = append(ws.BackendOrigins, bad)
		db.Put(context.Background(), "workspace", "w", "w", ws)
		if _, err := m.Create(context.Background(), "w", route.Request{RouteID: "invalid-" + strconv.Itoa(len(bad)), DeviceID: d.DeviceID, HostOrigin: bad, Kind: "direct"}); err == nil || p.opens.Load() != before {
			t.Fatal("unsafe origin accepted", bad, err)
		}
	}
}

func TestLateCloseReceiptCannotOverwriteReplacementDocuments(t *testing.T) {
	m, db, p, origin, _ := fixture(t)
	q := request(t, origin)
	r, err := m.Create(context.Background(), "w", q)
	if err != nil {
		t.Fatal(err)
	}
	p.closing = func(_ context.Context, b route.Binding) error {
		var current map[string]any
		db.Get(context.Background(), "host_service_route", b.RouteID, &current)
		current["studioInstance"] = "foreign-owner"
		if err := db.Put(context.Background(), "host_service_route", b.RouteID, "w", current); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	if _, err := m.Close(context.Background(), "w", q.RouteID); errs.CodeOf(err) != "DEVICE_ROUTE_RECEIPT_OWNER_CHANGED" {
		t.Fatal(err)
	}
	current, err := m.Get(context.Background(), "w", q.RouteID)
	if err != nil || current.StudioInstance != "foreign-owner" || current.State == "closed" || closure(t, db, r).Status == "closed" {
		t.Fatal(current, err)
	}
}

type proxyCarrier struct{ *carrier }

func (p proxyCarrier) PlanProxyRoute(ctx context.Context, d contracts.Device, h string, port int64) (map[string]string, error) {
	return p.PlanHostRoute(ctx, d, h, port)
}
func (p proxyCarrier) OpenProxyRoute(ctx context.Context, r proxyroute.Route) (string, error) {
	return p.OpenHostRoute(ctx, proxyroute.HostBinding(r))
}
func (p proxyCarrier) CloseProxyRoute(ctx context.Context, r proxyroute.Route, _ contracts.Device, beforeDispatch func() error) (string, error) {
	if r.Kind == "reverse" {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	return p.CloseHostRoute(ctx, proxyroute.HostBinding(r))
}
func (p proxyCarrier) ConfirmProxyRouteAbsent(ctx context.Context, r proxyroute.Route) (string, error) {
	return p.ConfirmHostRouteAbsent(ctx, proxyroute.HostBinding(r))
}
func (p proxyCarrier) VerifyProxyRoute(ctx context.Context, r proxyroute.Route) error {
	return p.VerifyHostRoute(ctx, proxyroute.HostBinding(r))
}

func TestRealProxyAndServiceClaimsRaceAcrossWorkspaceAndHardwareAlias(t *testing.T) {
	m, db, p, origin, d := fixture(t)
	ctx := context.Background()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	defer n.Close()
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": proxyCarrier{p}}, "engine", n.ClaimProxyRoute, n.VerifyProxyListener)
	alias := d
	alias.DeviceID = "same-hardware-alias"
	db.Put(ctx, "device", alias.DeviceID, "", alias)
	s, err := n.Open(ctx, netplane.Session{WorkspaceID: "neighbor", DeviceID: alias.DeviceID, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	p.plan = func() { arrived <- struct{}{}; <-release }
	q := request(t, origin)
	results := make(chan error, 2)
	go func() { _, err := m.Create(ctx, "w", q); results <- err }()
	go func() {
		_, err := n.PrepareProxyRoute(ctx, "neighbor", s.SessionID, alias, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: q.DevicePort})
		results <- err
	}()
	<-arrived
	<-arrived
	close(release)
	success, busy := 0, 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			success++
		} else if errs.CodeOf(err) == "DEVICE_ROUTE_PORT_BUSY" {
			busy++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || busy != 1 || p.opens.Load() != 1 || db.DispatchError() != nil {
		t.Fatal(success, busy, p.opens.Load(), db.DispatchError())
	}
	if err := db.Put(ctx, "unrelated", "still-writable", "neighbor", map[string]bool{"ok": true}); err != nil {
		t.Fatal("losing port claim poisoned neighbor", err)
	}
}

func TestExistingConflictingOwnersBlockIndexInitialization(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for i, kind := range []string{"proxy_route", "host_service_route"} {
		value := map[string]any{"platformIdentityRef": "android:same-hardware", "kind": "reverse", "state": "unresolved"}
		if i == 0 {
			value["proxyAddress"] = "127.0.0.1:18899"
		} else {
			value["deviceAddress"] = "127.0.0.1:18899"
		}
		if err := db.Put(ctx, kind, strconv.Itoa(i), strconv.Itoa(i), value); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := route.New(db, nil, "engine"); errs.CodeOf(err) != "DEVICE_ROUTE_PORT_OWNER_CONFLICT" {
		t.Fatal("conflicting owners accepted", err)
	}
}
