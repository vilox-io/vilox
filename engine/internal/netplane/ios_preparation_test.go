package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	"dev.vilox/engine/internal/store"
)

// Only the OS preference boundary is isolated. The real Netplane, TCP listener,
// SQLite transactions, iospreparation.Manager and durable host journal execute.
type iosPreferenceFixture struct {
	mu            sync.Mutex
	state         iospreparation.Snapshot
	writes        int
	beforeWrite   func(int, iospreparation.Swap)
	afterWrite    func(int) error
	readHook      func()
	requireSystem bool
}

func (p *iosPreferenceFixture) SystemAuthorizationRequired() bool { return p.requireSystem }

func fixtureIOSPreferences() *iosPreferenceFixture {
	p := json.RawMessage(`{"HTTPEnable":1,"HTTPProxy":"127.0.0.1","HTTPPort":7897,"HTTPSEnable":1,"HTTPSProxy":"127.0.0.1","HTTPSPort":7897,"SOCKSEnable":1,"SOCKSPort":7897,"SOCKSProxy":"127.0.0.1","ExceptionsList":["localhost"]}`)
	var effective map[string]any
	_ = json.Unmarshal(p, &effective)
	effective["__SCOPED__"] = map[string]json.RawMessage{"fixture0": p}
	raw, _ := json.Marshal(effective)
	return &iosPreferenceFixture{state: iospreparation.Snapshot{HostID: "fixture-host-only", UID: 503, SetID: "fixture-network-set", PrimaryRoutes: []iospreparation.PrimaryRoute{{Family: "IPv4", ServiceID: "fixture-service-uuid", Interface: "fixture0"}}, PrimaryServices: []string{"fixture-service-uuid"}, Services: []iospreparation.Service{{ID: "fixture-service-uuid", Name: "Fixture Wi-Fi", Interface: "fixture0", Enabled: true, ProxiesEnabled: true, Proxies: p, AppliedProxies: p}}, EffectiveProxies: raw}}
}
func cloneIOS[T any](v T) T {
	b, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(b, &out)
	return out
}
func (p *iosPreferenceFixture) Read(context.Context) (iospreparation.Snapshot, error) {
	p.mu.Lock()
	r := cloneIOS(p.state)
	hook := p.readHook
	p.readHook = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return r, nil
}
func (p *iosPreferenceFixture) QRCode(context.Context, string) ([]byte, error) {
	return []byte("isolated QR fixture"), nil
}
func (p *iosPreferenceFixture) Swap(_ context.Context, s iospreparation.Swap) (iospreparation.SwapReceipt, error) {
	p.mu.Lock()
	p.writes++
	count := p.writes
	before := p.beforeWrite
	p.mu.Unlock()
	if before != nil {
		before(count, s)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !reflect.DeepEqual(cloneIOS(p.state), cloneIOS(s.Expected)) {
		return iospreparation.SwapReceipt{Outcome: "rejected", Code: "FIXTURE_CAS_CONFLICT"}, nil
	}
	for i := range p.state.Services {
		for _, c := range s.Changes {
			if p.state.Services[i].ID == c.ServiceID {
				p.state.Services[i].Proxies = c.After
				p.state.Services[i].ProxiesEnabled = c.AfterEnabled
				if c.AfterEnabled {
					p.state.Services[i].AppliedProxies = c.After
				} else {
					p.state.Services[i].AppliedProxies = json.RawMessage(`null`)
				}
			}
		}
	}
	var effective map[string]json.RawMessage
	_ = json.Unmarshal(p.state.Services[0].AppliedProxies, &effective)
	scopes := map[string]json.RawMessage{}
	for _, route := range p.state.PrimaryRoutes {
		for _, service := range p.state.Services {
			if service.ID == route.ServiceID {
				scopes[route.Interface] = service.AppliedProxies
			}
		}
	}
	effective["__SCOPED__"], _ = json.Marshal(scopes)
	p.state.EffectiveProxies, _ = json.Marshal(effective)
	if p.afterWrite != nil {
		if e := p.afterWrite(count); e != nil {
			return iospreparation.SwapReceipt{}, e
		}
	}
	return iospreparation.SwapReceipt{Outcome: "applied"}, nil
}
func (p *iosPreferenceFixture) writeCount() int { p.mu.Lock(); defer p.mu.Unlock(); return p.writes }

func installFixtureIOS(t *testing.T, n *Netplane, p *iosPreferenceFixture, lease, engine string, authorize func(context.Context, iospreparation.Plan) error) {
	t.Helper()
	c := IOSPreparationConfig{EngineInstance: engine, SharedLeaseDirectory: lease, AuthorizeWriter: authorize}
	if e := n.installIOSPreparation(c, &iosPreparationPlatform{base: p, verify: func() error { return nil }, authorize: authorize}); e != nil {
		t.Fatal(e)
	}
}
func fixtureWriter(context.Context, iospreparation.Plan) error { return nil }

func iosPreparationNet(t *testing.T, authorize func(context.Context, iospreparation.Plan) error) (*Netplane, Session, *iosPreferenceFixture) {
	t.Helper()
	return iosPreparationNetAt(t, authorize, "simulator", "127.0.0.1", "", nil)
}

func iosPreparationNetAt(t *testing.T, authorize func(context.Context, iospreparation.Plan) error, runtime, host, lease string, preferences *iosPreferenceFixture) (*Netplane, Session, *iosPreferenceFixture) {
	t.Helper()
	n := setupNet(t)
	ctx := context.Background()
	var ws contracts.Workspace
	if _, e := n.DB.Get(ctx, "workspace", "w", &ws); e != nil {
		t.Fatal(e)
	}
	ws.Apps = map[string]string{"ios": "example.ordinary.app"}
	if e := n.DB.Put(ctx, "workspace", "w", "w", ws); e != nil {
		t.Fatal(e)
	}
	d := contracts.Device{DeviceID: "ios-fixture-device", Platform: "ios", Kind: runtime, PlatformIdentityRef: "ios:" + runtime + ":fixture", DebugTarget: "fixture-simulator-udid", BootIdentity: "fixture-boot", ConnectionGeneration: "fixture-connection", Presence: contracts.DevicePresence{Status: "present"}}
	if e := n.DB.Put(ctx, "device", d.DeviceID, "", d); e != nil {
		t.Fatal(e)
	}
	s, e := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: d.DeviceID, Address: net.JoinHostPort(host, "0"), SourceAddress: host, Rules: []Rule{{ID: "home", Path: "/home", Action: "mock", Status: 200, Body: "original"}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = n.PrepareProxyRoute(ctx, "w", s.SessionID, d, contracts.ProxyRouteRequest{Kind: "direct"}); e != nil {
		t.Fatal(e)
	}
	s = capturedSession(t, n, s.SessionID)
	if preferences == nil {
		preferences = fixtureIOSPreferences()
	}
	if lease == "" {
		lease = filepath.Join(t.TempDir(), "host-lease")
	}
	installFixtureIOS(t, n, preferences, lease, "test-studio", authorize)
	return n, s, preferences
}
func iosPlan(t *testing.T, n *Netplane, s Session) iospreparation.Record {
	t.Helper()
	r, e := n.IOSPreparation.Plan(context.Background(), "w", s.SessionID, IOSPreparationPlanOptions{AppID: "example.ordinary.app", ServiceIDs: []string{"fixture-service-uuid"}})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func iosAuth(r iospreparation.Record) iospreparation.Authorization {
	ids := []string{}
	for _, c := range r.Plan.Changes {
		ids = append(ids, c.ServiceID)
	}
	return iospreparation.Authorization{PlanHash: r.Plan.Hash, BindingHash: r.Plan.BindingHash, SharedHostApproved: true, ServiceIDs: ids}
}
func iosClosure(t *testing.T, n *Netplane, r iospreparation.Record) contracts.ResourceClosure {
	t.Helper()
	var c contracts.ResourceClosure
	if _, e := n.DB.Get(context.Background(), "closure", preparationResourceID(r.Plan.ID), &c); e != nil {
		t.Fatal(e)
	}
	return c
}
func assertIOSListener(t *testing.T, n *Netplane, s Session) {
	t.Helper()
	if got := sessionBody(t, n, s); got != "original" {
		t.Fatal(got)
	}
}

func TestIOSPreparationRealOwnerClaimRestoreBeforeListener(t *testing.T) {
	ctx := context.Background()
	n, s, p := iosPreparationNet(t, fixtureWriter)
	neighbor := openMock(t, n, "neighbor")
	r := iosPlan(t, n, s)
	if p.writeCount() != 0 || r.Plan.Binding.ProxyAddress != s.Address || r.Plan.Binding.HostAddress != s.Address || r.Plan.Binding.SessionGeneration != s.Generation || r.Plan.Binding.NetworkBindingID != s.BindingID || r.Plan.Binding.ListenerID == "" || r.Plan.Binding.RouteID != s.RouteID {
		t.Fatal("not bound to actual owner", r)
	}
	var ca struct {
		Certificate string `json:"certificate"`
	}
	if _, e := n.DB.Get(ctx, "network_ca", hostCARecordID, &ca); e != nil {
		t.Fatal(e)
	}
	p.beforeWrite = func(count int, _ iospreparation.Swap) {
		c := iosClosure(t, n, r)
		if !c.Critical || c.OwnerID != s.SessionID || c.Kind != "ios_proxy_configuration" {
			t.Fatal(c)
		}
		var stored iosPreparationDocument
		if _, e := n.DB.Get(ctx, "ios_capture_preparation", r.Plan.ID, &stored); e != nil || !stored.Claimed {
			t.Fatal("I/O before SQLite claim", e)
		}
		paths, _ := filepath.Glob(filepath.Join(n.IOSPreparation.config.SharedLeaseDirectory, "*.json"))
		if len(paths) != 1 {
			t.Fatal(paths)
		}
		var journal struct {
			Active  map[string]string
			Records map[string]iospreparation.Record
		}
		b, e := os.ReadFile(paths[0])
		if e != nil || json.Unmarshal(b, &journal) != nil {
			t.Fatal(e)
		}
		wanted := "applying"
		if count == 2 {
			wanted = "restoring"
			assertIOSListener(t, n, s)
		}
		if journal.Active["host-proxy"] != r.Plan.ID || journal.Records[r.Plan.ID].State != wanted {
			t.Fatal("I/O before durable host fence", journal)
		}
	}
	applied, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r))
	if e != nil || !applied.ProxyVerified || applied.TrustVerified || applied.AppTLSVerified {
		t.Fatal(applied, e)
	}
	if _, e = n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); e == nil || e.Error() != "IOS_PREPARATION_CLEANUP_REQUIRED" {
		t.Fatal("attempt silently inherited shared proxy", e)
	}
	if e = n.CloseSession(ctx, "w", s.SessionID); e != nil {
		t.Fatal(e)
	}
	if p.writeCount() != 2 || iosClosure(t, n, r).Status != "closed" {
		t.Fatal("restore/closure missing")
	}
	if c, e := net.DialTimeout("tcp", s.Address, 100*time.Millisecond); e == nil {
		c.Close()
		t.Fatal("listener not stopped after restore")
	}
	if got := sessionBody(t, n, neighbor); got != "neighbor" {
		t.Fatal("neighbor closed", got)
	}
}

func TestIOSPreparationWriterDeploymentAndExactAuthorization(t *testing.T) {
	n, s, p := iosPreparationNet(t, nil)
	r := iosPlan(t, n, s)
	ctx := context.Background()
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); !errors.Is(e, ErrIOSWriterUnavailable) || p.writeCount() != 0 {
		t.Fatal(e)
	}
	var c contracts.ResourceClosure
	if _, e := n.DB.Get(ctx, "closure", preparationResourceID(r.Plan.ID), &c); !errors.Is(e, store.ErrNotFound) {
		t.Fatal("undeployed writer claimed a resource", e)
	}
	n.IOSPreparation.config.AuthorizeWriter = fixtureWriter
	a := iosAuth(r)
	a.ServiceIDs = []string{"Fixture Wi-Fi"}
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, a); !errors.Is(e, iospreparation.ErrAuthorization) || p.writeCount() != 0 {
		t.Fatal(e)
	}
	if _, e := n.IOSPreparation.Get(ctx, "other-workspace", r.Plan.ID); !errors.Is(e, store.ErrNotFound) {
		t.Fatal("workspace scope escaped", e)
	}
}

func TestIOSPreparationRejectsForgedPublishedBindingHash(t *testing.T) {
	n, session, preferences := iosPreparationNet(t, fixtureWriter)
	r := iosPlan(t, n, session)
	ctx := context.Background()
	if r.Plan.BindingHash == "" || r.Plan.BindingHash != iospreparation.BindingHash(r.Plan.Binding) {
		t.Fatal("Plan omitted the caller-usable binding hash")
	}
	a := iosAuth(r)
	a.BindingHash = strings.Repeat("0", 64)
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, a); !errors.Is(e, iospreparation.ErrAuthorization) || preferences.writeCount() != 0 {
		t.Fatal("forged authorization dispatched", e)
	}
	var saved iosPreparationDocument
	if _, e := n.DB.Get(ctx, "ios_capture_preparation", r.Plan.ID, &saved); e != nil {
		t.Fatal(e)
	}
	saved.Record.Plan.BindingHash = strings.Repeat("0", 64)
	saved.Record.Plan.Hash = iospreparation.PlanHash(saved.Record.Plan)
	if e := n.DB.Put(ctx, "ios_capture_preparation", r.Plan.ID, "w", saved); e != nil {
		t.Fatal(e)
	}
	if _, e := n.IOSPreparation.Get(ctx, "w", r.Plan.ID); e == nil || preferences.writeCount() != 0 {
		t.Fatal("rehashed forged binding accepted", e)
	}
}

func TestIOSPreparationSQLiteClaimFailureHasNoDispatch(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	r := iosPlan(t, n, s)
	ctx := context.Background()
	_, e := n.DB.DB.Exec(`CREATE TRIGGER ios_claim_abort BEFORE INSERT ON docs WHEN NEW.kind='closure' AND json_extract(NEW.body,'$.kind')='ios_proxy_configuration' BEGIN SELECT RAISE(IGNORE); END`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e == nil || p.writeCount() != 0 {
		t.Fatal(e)
	}
	var d iosPreparationDocument
	if _, e = n.DB.Get(ctx, "ios_capture_preparation", r.Plan.ID, &d); e != nil || d.Claimed {
		t.Fatal("non-atomic claim", e)
	}
	if _, e = n.DB.DB.Exec(`DROP TRIGGER ios_claim_abort`); e != nil {
		t.Fatal(e)
	}
	if _, e = n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e != nil {
		t.Fatal(e)
	}
	if e = n.CloseSession(ctx, "w", s.SessionID); e != nil {
		t.Fatal(e)
	}
}

func TestIOSPreparationDurabilityQuarantineRejectsNewApply(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	r := iosPlan(t, n, s)
	ctx := context.Background()
	if _, e := n.DB.DB.Exec(`CREATE TRIGGER ios_fatal_write BEFORE INSERT ON events WHEN NEW.kind='fixture.durability' BEGIN SELECT RAISE(ABORT,'fixture durability failed'); END`); e != nil {
		t.Fatal(e)
	}
	if e := n.DB.Append(ctx, "w", "fixture.durability", "fixture", nil); e == nil || n.DB.DispatchError() == nil {
		t.Fatal("durability failure did not quarantine dispatch", e)
	}
	if _, e := n.DB.DB.Exec(`DROP TRIGGER ios_fatal_write`); e != nil {
		t.Fatal(e)
	}
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e == nil || p.writeCount() != 0 {
		t.Fatal("quarantined state dispatched configuration", e)
	}
	var d iosPreparationDocument
	if _, e := n.DB.Get(ctx, "ios_capture_preparation", r.Plan.ID, &d); e != nil || d.Claimed {
		t.Fatal("quarantined state claimed ownership", e)
	}
}

func TestIOSPreparationClaimedBeforeJournalDispatchClosesWithoutWrite(t *testing.T) {
	n, session, preferences := iosPreparationNet(t, fixtureWriter)
	r := iosPlan(t, n, session)
	ctx := context.Background()
	// Exact crash window: the real SQLite Claim committed, while the durable
	// Manager journal still says planned and has never dispatched a command.
	if e := n.IOSPreparation.claim(ctx, r); e != nil {
		t.Fatal(e)
	}
	if e := n.CloseSession(ctx, "w", session.SessionID); e != nil {
		t.Fatal(e)
	}
	c := iosClosure(t, n, r)
	if c.Status != "closed" || !strings.HasPrefix(c.ProofRef, "ios-proxy-not-dispatched:") || preferences.writeCount() != 0 {
		t.Fatal("pre-dispatch crash falsely required or performed restoration", c)
	}
}

func TestIOSPreparationApplyPublicationFailureFencesBeforeWrite(t *testing.T) {
	n, session, preferences := iosPreparationNet(t, fixtureWriter)
	r := iosPlan(t, n, session)
	ctx := context.Background()
	if _, e := n.DB.DB.Exec(`CREATE TRIGGER ios_applying_conflict BEFORE UPDATE ON docs WHEN NEW.kind='ios_capture_preparation' AND json_extract(NEW.body,'$.record.state')='applying' BEGIN SELECT RAISE(IGNORE); END`); e != nil {
		t.Fatal(e)
	}
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); !errors.Is(e, store.ErrConflict) || preferences.writeCount() != 0 {
		t.Fatal("dispatch preceded applying publication", e)
	}
	if _, e := n.DB.DB.Exec(`DROP TRIGGER ios_applying_conflict`); e != nil {
		t.Fatal(e)
	}
	if e := n.CloseSession(ctx, "w", session.SessionID); e != nil || preferences.writeCount() != 0 || iosClosure(t, n, r).Status != "closed" {
		t.Fatal("failed pre-dispatch publication could not reconcile read-only", e)
	}
}

func TestIOSPreparationRestorePublicationFailureKeepsListenerAndLease(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	ctx := context.Background()
	r := iosPlan(t, n, s)
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e != nil {
		t.Fatal(e)
	}
	trigger := fmt.Sprintf(`CREATE TRIGGER ios_close_abort BEFORE UPDATE ON docs WHEN NEW.kind='closure' AND NEW.id='%s' AND json_extract(NEW.body,'$.status')='closed' BEGIN SELECT RAISE(IGNORE); END`, preparationResourceID(r.Plan.ID))
	if _, e := n.DB.DB.Exec(trigger); e != nil {
		t.Fatal(e)
	}
	if e := n.CloseSession(ctx, "w", s.SessionID); e == nil {
		t.Fatal("publication failure concealed")
	}
	assertIOSListener(t, n, s)
	if iosClosure(t, n, r).Status == "closed" || p.writeCount() != 2 {
		t.Fatal("SQL closure falsely closed or restore absent")
	}
	if _, e := n.DB.DB.Exec(`DROP TRIGGER ios_close_abort`); e != nil {
		t.Fatal(e)
	}
	if e := n.CloseSession(ctx, "w", s.SessionID); e != nil || p.writeCount() != 2 {
		t.Fatal("restore replayed or closure unconfirmed", e)
	}
}

func TestIOSPreparationUnknownRestoreCannotStopOrReplay(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	ctx := context.Background()
	r := iosPlan(t, n, s)
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e != nil {
		t.Fatal(e)
	}
	p.afterWrite = func(count int) error {
		if count == 2 {
			return context.DeadlineExceeded
		}
		return nil
	}
	if e := n.CloseSession(ctx, "w", s.SessionID); !errors.Is(e, iospreparation.ErrUnknown) {
		t.Fatal(e)
	}
	assertIOSListener(t, n, s)
	if iosClosure(t, n, r).Status != "unresolved" {
		t.Fatal("unknown restore retired")
	}
	if e := n.CloseSession(ctx, "w", s.SessionID); e != nil || p.writeCount() != 2 {
		t.Fatal("unknown restoration replayed", e)
	}
}

func TestIOSPreparationExternalRewriteIsPreservedThroughShutdown(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	ctx := context.Background()
	r := iosPlan(t, n, s)
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e != nil {
		t.Fatal(e)
	}
	p.mu.Lock()
	applied := cloneIOS(p.state)
	p.state.Services[0].Proxies = json.RawMessage(`{"HTTPProxy":"external-owner","HTTPPort":5555}`)
	p.mu.Unlock()
	if e := n.Close(); e == nil {
		t.Fatal("shutdown released live shared-host obligation")
	}
	assertIOSListener(t, n, s)
	if p.writeCount() != 1 || iosClosure(t, n, r).Status != "unresolved" {
		t.Fatal("external setting overwritten")
	}
	p.mu.Lock()
	p.state = applied
	p.mu.Unlock()
	if e := n.Close(); e != nil || p.writeCount() != 2 {
		t.Fatal(e)
	}
}

func TestIOSPreparationDeviceCAAndSessionChangesRejectNewApply(t *testing.T) {
	for _, kind := range []string{"device", "ca", "session", "ended"} {
		t.Run(kind, func(t *testing.T) {
			n, s, p := iosPreparationNet(t, fixtureWriter)
			ctx := context.Background()
			r := iosPlan(t, n, s)
			switch kind {
			case "device":
				var d contracts.Device
				_, _ = n.DB.Get(ctx, "device", s.DeviceID, &d)
				d.ConnectionGeneration = "replacement"
				if e := n.DB.Put(ctx, "device", d.DeviceID, "", d); e != nil {
					t.Fatal(e)
				}
			case "ca":
				fixtureDB, e := store.Open(t.TempDir())
				if e != nil {
					t.Fatal(e)
				}
				defer fixtureDB.Close()
				if _, e = EnsureHostCA(fixtureDB); e != nil {
					t.Fatal(e)
				}
				var saved map[string]any
				if _, e = fixtureDB.Get(ctx, "network_ca", hostCARecordID, &saved); e != nil {
					t.Fatal(e)
				}
				if e = n.DB.Put(ctx, "network_ca", hostCARecordID, "", saved); e != nil {
					t.Fatal(e)
				}
			case "session":
				n.mu.Lock()
				var current Session
				_, _ = n.DB.Get(ctx, "network_session", s.SessionID, &current)
				current.Generation = "replacement"
				if e := n.DB.Put(ctx, "network_session", s.SessionID, "w", current); e != nil {
					t.Fatal(e)
				}
				n.listeners[s.SessionID].session = current
				n.mu.Unlock()
			case "ended":
				if e := n.CloseSession(ctx, "w", s.SessionID); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e == nil || p.writeCount() != 0 {
				t.Fatal("stale binding dispatched", e)
			}
		})
	}
}

func TestIOSPreparationEndedSessionStillReconcilesOriginalResource(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	ctx := context.Background()
	r := iosPlan(t, n, s)
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); e != nil {
		t.Fatal(e)
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	delete(n.listeners, s.SessionID)
	n.mu.Unlock()
	_ = l.net.Close()
	_ = l.server.Close()
	l.current.stop()
	l.current.Transport.CloseIdleConnections()
	<-l.serveDone
	var ended Session
	_, _ = n.DB.Get(ctx, "network_session", s.SessionID, &ended)
	ended.State = "ended"
	if e := n.DB.Put(ctx, "network_session", s.SessionID, "w", ended); e != nil {
		t.Fatal(e)
	}
	if e := n.CloseSession(ctx, "w", s.SessionID); e != nil || p.writeCount() != 2 || iosClosure(t, n, r).Status != "closed" {
		t.Fatal("ended early-return skipped original Mac restore", e)
	}
}

func TestIOSPreparationRestartInventoryDoesNotRetireUnknownOrResume(t *testing.T) {
	n, s, p := iosPreparationNet(t, fixtureWriter)
	ctx := context.Background()
	r := iosPlan(t, n, s)
	p.afterWrite = func(int) error { return context.DeadlineExceeded }
	if _, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r)); !errors.Is(e, iospreparation.ErrUnknown) {
		t.Fatal(e)
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	delete(n.listeners, s.SessionID)
	n.mu.Unlock()
	_ = l.net.Close()
	_ = l.server.Close()
	l.current.stop()
	l.current.Transport.CloseIdleConnections()
	<-l.serveDone
	next := New(n.DB, n.Evidence)
	next.Routes = proxyroute.New(n.DB, map[string]proxyroute.Adapter{"ios": &directRouteProbe{}}, "new-engine", next.ClaimProxyRoute, next.VerifyProxyListener)
	installFixtureIOS(t, next, p, n.IOSPreparation.config.SharedLeaseDirectory, "new-engine", fixtureWriter)
	if e := next.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	before, _ := n.DB.List(ctx, "ios_capture_preparation", "w")
	cBefore := iosClosure(t, n, r)
	recovered, e := next.IOSPreparation.RecoverReadOnly(ctx)
	if e != nil || len(recovered) != 1 || !recovered[0].NeedsReconciliation || recovered[0].OriginalEngineInstance != "test-studio" {
		t.Fatal(recovered, e)
	}
	after, _ := n.DB.List(ctx, "ios_capture_preparation", "w")
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(cBefore, iosClosure(t, n, r)) || p.writeCount() != 1 {
		t.Fatal("new PID invented retirement")
	}
	if _, e = next.Resume(ctx, "w", capturedSession(t, next, s.SessionID)); e == nil || e.Error() != "IOS_PREPARATION_CLEANUP_REQUIRED" {
		t.Fatal("old listener identity was resumed", e)
	}
	p.afterWrite = nil
	if e = next.CloseSession(ctx, "w", s.SessionID); e != nil || p.writeCount() != 2 || iosClosure(t, n, r).Status != "closed" {
		t.Fatal("old session could not clean up", e)
	}
}

func TestIOSPreparationSeparateEngineStateRootsShareHostLease(t *testing.T) {
	ctx := context.Background()
	lease := filepath.Join(t.TempDir(), "shared-host-lease")
	preferences := fixtureIOSPreferences()
	first, firstSession, _ := iosPreparationNetAt(t, fixtureWriter, "simulator", "127.0.0.1", lease, preferences)
	firstPlan := iosPlan(t, first, firstSession)
	if _, e := first.IOSPreparation.Apply(ctx, "w", firstPlan.Plan.ID, iosAuth(firstPlan)); e != nil {
		t.Fatal(e)
	}
	second, secondSession, _ := iosPreparationNetAt(t, fixtureWriter, "simulator", "127.0.0.1", lease, preferences)
	secondPlan := iosPlan(t, second, secondSession)
	if first.DB.Root == second.DB.Root {
		t.Fatal("fixture did not create separate Engine state roots")
	}
	if _, e := second.IOSPreparation.Apply(ctx, "w", secondPlan.Plan.ID, iosAuth(secondPlan)); !errors.Is(e, iospreparation.ErrLease) || preferences.writeCount() != 1 {
		t.Fatal("second Engine claimed host-wide proxy", e)
	}
	var doc iosPreparationDocument
	if _, e := second.DB.Get(ctx, "ios_capture_preparation", secondPlan.Plan.ID, &doc); e != nil || doc.Claimed {
		t.Fatal("occupied host lease still claimed SQLite owner", e)
	}
	assertIOSListener(t, first, firstSession)
	assertIOSListener(t, second, secondSession)
	if e := first.CloseSession(ctx, "w", firstSession.SessionID); e != nil {
		t.Fatal(e)
	}
	// Its original snapshot now differs: release does not authorize replay of a
	// stale second plan. A new reviewed plan is required.
	if _, e := second.IOSPreparation.Apply(ctx, "w", secondPlan.Plan.ID, iosAuth(secondPlan)); !errors.Is(e, iospreparation.ErrConflict) || preferences.writeCount() != 2 {
		t.Fatal("stale neighboring plan dispatched", e)
	}
}

func TestIOSPreparationPhysicalManualPendingDoesNotClaimAppTrust(t *testing.T) {
	addresses, e := net.InterfaceAddrs()
	if e != nil {
		t.Fatal(e)
	}
	host := ""
	for _, a := range addresses {
		if ip, _, e := net.ParseCIDR(a.String()); e == nil && ip.To4() != nil && ip.IsGlobalUnicast() && !ip.IsLoopback() {
			host = ip.String()
			break
		}
	}
	if host == "" {
		t.Skip("physical-route fixture requires an actual local non-loopback IPv4 listener; no device acceptance is claimed")
	}
	n, session, preferences := iosPreparationNetAt(t, nil, "physical", host, "", nil)
	ctx := context.Background()
	r, e := n.IOSPreparation.Plan(ctx, "w", session.SessionID, IOSPreparationPlanOptions{AppID: "example.ordinary.app", DeliveryURL: "https://preparation.fixture.invalid/exact-materials"})
	if e != nil {
		t.Fatal(e)
	}
	applied, e := n.IOSPreparation.Apply(ctx, "w", r.Plan.ID, iosAuth(r))
	if e != nil || applied.State != "manual_pending" || applied.ProxyVerified || applied.TrustVerified || applied.AppTLSVerified || preferences.writeCount() != 0 {
		t.Fatal("manual materials were promoted to App/trust proof", applied, e)
	}
	if _, e = n.IOSPreparation.Verify(ctx, "w", r.Plan.ID); !errors.Is(e, iospreparation.ErrManual) {
		t.Fatal("manual settings falsely verified", e)
	}
	if e = n.CloseSession(ctx, "w", session.SessionID); !errors.Is(e, iospreparation.ErrManual) {
		t.Fatal("physical preparation falsely restored", e)
	}
	assertIOSListener(t, n, session)
	if iosClosure(t, n, r).Status != "unresolved" || preferences.writeCount() != 0 {
		t.Fatal("manual closure released its original listener")
	}
	// Tear down only the isolated test process transport; the persisted
	// preparation stays unresolved, exactly as an interrupted host would.
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	delete(n.listeners, session.SessionID)
	n.mu.Unlock()
	_ = l.net.Close()
	_ = l.server.Close()
	l.current.stop()
	l.current.Transport.CloseIdleConnections()
	<-l.serveDone
}

func TestIOSPreparationComponentAndLeaseAreExplicit(t *testing.T) {
	n := setupNet(t)
	if e := n.ConfigureIOSPreparation(IOSPreparationConfig{}); e == nil {
		t.Fatal("implicit component accepted")
	}
	if e := n.installIOSPreparation(IOSPreparationConfig{EngineInstance: "engine", SharedLeaseDirectory: filepath.Join(n.DB.Root, "private-lease")}, fixtureIOSPreferences()); e == nil {
		t.Fatal("per-Engine DB lease passed as host-wide")
	}
	// Constructing a read-only deployment cannot imply writer authorization.
	if !bytes.Contains([]byte(ErrIOSWriterUnavailable.Error()), []byte("NOT_DEPLOYED")) {
		t.Fatal("deployment gate absent")
	}
}
