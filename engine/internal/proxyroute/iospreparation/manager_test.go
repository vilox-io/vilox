package iospreparation

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"howett.net/plist"
)

var ctx = context.Background()

func testRequest(t *testing.T) Request {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(42), Subject: pkix.Name{CommonName: "Isolated preparation test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	return Request{Binding: Binding{EngineInstance: "engine", WorkspaceID: "workspace", SessionID: "session", ListenerID: "listener", HostAddress: "127.0.0.1:54321", SessionGeneration: "1", NetworkBindingID: "binding", RouteID: "route", DeviceID: "sim-device", PlatformIdentity: "ios:sim-udid", DebugTarget: "sim-udid", BootIdentity: "boot-1", ConnectionGeneration: "connection-1", AppID: "example.ordinary.app", RuntimeKind: "simulator", ProxyAddress: "127.0.0.1:54321", CASHA256: hashBytes(der)}, ServiceIDs: []string{"service-uuid"}, CADER: der}
}

func snapshotFixture() Snapshot {
	props := json.RawMessage(`{"HTTPEnable":1,"HTTPProxy":"127.0.0.1","HTTPPort":7897,"HTTPSEnable":1,"HTTPSProxy":"127.0.0.1","HTTPSPort":7897,"SOCKSEnable":1,"SOCKSProxy":"127.0.0.1","SOCKSPort":7897,"ProxyAutoConfigEnable":1,"ProxyAutoConfigURLString":"https://example.invalid/proxy.pac","ExceptionsList":["localhost","*.example.invalid"],"UnknownFutureSetting":{"flag":1}}`)
	var effective map[string]any
	_ = json.Unmarshal(props, &effective)
	effective["__SCOPED__"] = map[string]json.RawMessage{"en0": props}
	raw, _ := json.Marshal(effective)
	return Snapshot{HostID: "host-uuid", UID: 503, SetID: "set-uuid", PrimaryRoutes: []PrimaryRoute{{Family: "IPv4", ServiceID: "service-uuid", Interface: "en0"}}, PrimaryServices: []string{"service-uuid"}, Services: []Service{{ID: "service-uuid", Name: "Wi-Fi", Interface: "en0", Enabled: true, ProxiesEnabled: true, Proxies: props, AppliedProxies: props}}, EffectiveProxies: raw}
}

func clone[T any](v T) T { b, _ := json.Marshal(v); var x T; _ = json.Unmarshal(b, &x); return x }

type memoryPlatform struct {
	s         Snapshot
	writes    int
	before    func(Swap)
	after     func() error
	readError error
	receipt   *SwapReceipt
}

func (p *memoryPlatform) SystemAuthorizationRequired() bool { return false }

func (p *memoryPlatform) Read(context.Context) (Snapshot, error) {
	if p.readError != nil {
		return Snapshot{}, p.readError
	}
	return clone(p.s), nil
}
func (p *memoryPlatform) QRCode(context.Context, string) ([]byte, error) {
	return []byte("fixture QR only"), nil
}
func (p *memoryPlatform) Swap(_ context.Context, s Swap) (SwapReceipt, error) {
	p.writes++
	if p.before != nil {
		p.before(s)
	}
	if p.receipt != nil {
		return *p.receipt, nil
	}
	if !frozenEqual(p.s, s.Expected) {
		return SwapReceipt{Outcome: "rejected", Code: "CAS"}, nil
	}
	for i := range p.s.Services {
		for _, c := range s.Changes {
			if p.s.Services[i].ID == c.ServiceID {
				p.s.Services[i].Proxies = c.After
				p.s.Services[i].ProxiesEnabled = c.AfterEnabled
				if c.AfterEnabled {
					p.s.Services[i].AppliedProxies = c.After
				} else {
					p.s.Services[i].AppliedProxies = json.RawMessage(`null`)
				}
			}
		}
	}
	if equalJSON(p.s.Services[0].AppliedProxies, json.RawMessage(`null`)) {
		p.s.EffectiveProxies = json.RawMessage(`null`)
	} else {
		var effective map[string]json.RawMessage
		_ = json.Unmarshal(p.s.Services[0].AppliedProxies, &effective)
		var previous map[string]json.RawMessage
		_ = json.Unmarshal(p.s.EffectiveProxies, &previous)
		var scopes map[string]json.RawMessage
		_ = json.Unmarshal(previous["__SCOPED__"], &scopes)
		if scopes == nil {
			scopes = map[string]json.RawMessage{}
		}
		for _, route := range p.s.PrimaryRoutes {
			for _, service := range p.s.Services {
				if service.ID == route.ServiceID {
					scopes[route.Interface] = service.AppliedProxies
				}
			}
		}
		effective["__SCOPED__"], _ = json.Marshal(scopes)
		for _, key := range []string{"__SUPPLEMENTAL__", "__SERVICES__"} {
			if raw, ok := previous[key]; ok {
				effective[key] = raw
			}
		}
		p.s.EffectiveProxies, _ = json.Marshal(effective)
	}
	if p.after != nil {
		if e := p.after(); e != nil {
			return SwapReceipt{}, e
		}
	}
	return SwapReceipt{Outcome: "applied"}, nil
}

func hooks() Hooks {
	return Hooks{ValidateLive: func(context.Context, Binding) error { return nil }, ValidateCleanup: func(context.Context, Record) error { return nil }, Claim: func(context.Context, Record) error { return nil }, Publish: func(context.Context, Record) error { return nil }}
}
func fixture(t *testing.T) (*Manager, *memoryPlatform, Request) {
	t.Helper()
	p := &memoryPlatform{s: snapshotFixture()}
	m, e := New(filepath.Join(t.TempDir(), "lease"), p, hooks())
	if e != nil {
		t.Fatal(e)
	}
	return m, p, testRequest(t)
}
func plan(t *testing.T, m *Manager, r Request) Record {
	t.Helper()
	p, e := m.Plan(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func auth(r Record) Authorization {
	ids := []string{}
	for _, c := range r.Plan.Changes {
		ids = append(ids, c.ServiceID)
	}
	return Authorization{PlanHash: r.Plan.Hash, BindingHash: r.Plan.BindingHash, SharedHostApproved: true, ServiceIDs: ids}
}

func TestExactPlanReadbackRestore(t *testing.T) {
	m, p, req := fixture(t)
	original := clone(p.s)
	r := plan(t, m, req)
	if p.writes != 0 || r.ProxyVerified || r.TrustVerified || r.AppTLSVerified || !bytes.Contains(r.Plan.Changes[0].Before, []byte("UnknownFutureSetting")) {
		t.Fatal("plan lost original or claimed effects", r)
	}
	a := auth(r)
	a.SharedHostApproved = false
	if _, e := m.Apply(ctx, r.Plan.ID, a); !errors.Is(e, ErrAuthorization) {
		t.Fatal(e)
	}
	a = auth(r)
	a.ServiceIDs = []string{"Wi-Fi"}
	if _, e := m.Apply(ctx, r.Plan.ID, a); !errors.Is(e, ErrAuthorization) {
		t.Fatal(e)
	}
	a = auth(r)
	a.BindingHash = "different-session"
	if _, e := m.Apply(ctx, r.Plan.ID, a); !errors.Is(e, ErrAuthorization) {
		t.Fatal(e)
	}
	applied, e := m.Apply(ctx, r.Plan.ID, auth(r))
	if e != nil || !applied.ProxyVerified || applied.AppTLSVerified || applied.TrustVerified || p.writes != 1 {
		t.Fatal(applied, e)
	}
	if _, e = m.Apply(ctx, r.Plan.ID, auth(r)); e != nil || p.writes != 1 {
		t.Fatal("replayed", e)
	}
	closed, e := m.Close(ctx, r.Plan.ID)
	if e != nil || !closed.RestoreVerified || closed.State != "closed" || p.writes != 2 || !frozenEqual(p.s, original) {
		t.Fatal(closed, e)
	}
	if _, e = m.Close(ctx, r.Plan.ID); e != nil || p.writes != 2 {
		t.Fatal("restore replayed", e)
	}
	m.hooks.ValidateCleanup = func(context.Context, Record) error { return errors.New("cleanup owner replaced") }
	if _, e = m.Close(ctx, r.Plan.ID); e == nil || p.writes != 2 {
		t.Fatal("closed receipt published to unchecked owner", e)
	}
}

func TestExternalChangesPreservedAndLeaseSurvivesRestart(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	p.s.Services[0].Proxies = json.RawMessage(`{"HTTPProxy":"external-owner","HTTPPort":1111}`)
	m2, e := New(m.root, p, hooks())
	if e != nil {
		t.Fatal(e)
	}
	closed, e := m2.Close(ctx, r.Plan.ID)
	if !errors.Is(e, ErrConflict) || closed.State == "closed" || p.writes != 1 || closed.RestoreVerified {
		t.Fatal(closed, e)
	}
	// Another Engine/state root shares the host lease even though its plan is fresh.
	req.Binding.EngineInstance = "other-engine"
	r2 := plan(t, m2, req)
	if _, e = m2.Apply(ctx, r2.Plan.ID, auth(r2)); !errors.Is(e, ErrLease) || p.writes != 1 {
		t.Fatal("lease lost", e)
	}
}

func TestUnknownDispatchNeverReplayedAndReadOnlyReconciles(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	p.after = func() error { return context.DeadlineExceeded }
	if result, e := m.Apply(ctx, r.Plan.ID, auth(r)); !errors.Is(e, ErrUnknown) || result.State != "unresolved" {
		t.Fatal(result, e)
	}
	m2, _ := New(m.root, p, hooks())
	if _, e := m2.Apply(ctx, r.Plan.ID, auth(r)); e != nil || p.writes != 1 {
		t.Fatal("apply replayed", e)
	}
	if result, e := m2.Verify(ctx, r.Plan.ID); e != nil || !result.ProxyVerified || p.writes != 1 {
		t.Fatal(result, e)
	}
	if result, e := m2.Close(ctx, r.Plan.ID); !errors.Is(e, ErrUnknown) || result.State != "unresolved" || p.writes != 2 {
		t.Fatal(result, e)
	}
	if result, e := m2.Close(ctx, r.Plan.ID); e != nil || !result.RestoreVerified || p.writes != 2 {
		t.Fatal("restoration replay or unproven", result, e)
	}
}

func TestUnknownBeforeEffectRemainsFencedUntilReadbackClose(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	p.receipt = &SwapReceipt{Outcome: "unknown"}
	_, _ = m.Apply(ctx, r.Plan.ID, auth(r))
	_, _ = m.Apply(ctx, r.Plan.ID, auth(r))
	if p.writes != 1 {
		t.Fatal("unknown was replayed")
	}
	if _, e := m.Verify(ctx, r.Plan.ID); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	closed, e := m.Close(ctx, r.Plan.ID)
	if e != nil || !closed.RestoreVerified || p.writes != 1 {
		t.Fatal(closed, e)
	}
}

func TestConcurrentManagersUseOneHostTransactionLock(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	m2, e := New(m.root, p, hooks())
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	m.hooks.Claim = func(context.Context, Record) error { close(entered); <-release; return nil }
	done := make(chan error, 1)
	go func() { _, e := m.Apply(ctx, r.Plan.ID, auth(r)); done <- e }()
	<-entered
	_, e = m2.Apply(ctx, r.Plan.ID, auth(r))
	close(release)
	if !errors.Is(e, ErrLease) {
		t.Fatal("second Engine entered locked host transaction", e)
	}
	if e = <-done; e != nil || p.writes != 1 {
		t.Fatal(e, p.writes)
	}
}

func TestRejectedCommandIsBeforeEffectAndDoesNotBecomeUnknown(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	p.receipt = &SwapReceipt{Outcome: "rejected", Code: "SC_PREFERENCES_CAS_CONFLICT"}
	result, e := m.Apply(ctx, r.Plan.ID, auth(r))
	if e == nil || errors.Is(e, ErrUnknown) || result.State != "rejected" || result.ProxyVerified {
		t.Fatal(result, e)
	}
	r2 := plan(t, m, req)
	p.receipt = nil
	if _, e = m.Apply(ctx, r2.Plan.ID, auth(r2)); e != nil || p.writes != 2 {
		t.Fatal("safe rejection leaked lease", e)
	}
}

func TestAbsentDisabledOriginalRestoresWithoutInventedDictionary(t *testing.T) {
	m, p, req := fixture(t)
	p.s.Services[0].Proxies = json.RawMessage(`null`)
	p.s.Services[0].AppliedProxies = json.RawMessage(`null`)
	p.s.Services[0].ProxiesEnabled = false
	p.s.EffectiveProxies = json.RawMessage(`null`)
	original := clone(p.s)
	r := plan(t, m, req)
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	closed, e := m.Close(ctx, r.Plan.ID)
	if e != nil || !closed.RestoreVerified || !frozenEqual(p.s, original) {
		t.Fatal(closed, e)
	}
}

func TestRestoreRejectionIsPreciseAndNeverImplicitlyRetried(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	p.receipt = &SwapReceipt{Outcome: "rejected", Code: "SC_PREFERENCES_LOCK_1003"}
	result, e := m.Close(ctx, r.Plan.ID)
	if e == nil || errors.Is(e, ErrUnknown) || result.State != "restore_rejected" || result.RestoreVerified {
		t.Fatal(result, e)
	}
	_, _ = m.Close(ctx, r.Plan.ID)
	if p.writes != 2 {
		t.Fatal("restoration rejection was retried", p.writes)
	}
	p.s = clone(r.Plan.Original)
	if result, e = m.Close(ctx, r.Plan.ID); e != nil || !result.RestoreVerified || p.writes != 2 {
		t.Fatal(result, e)
	}
}

func TestOriginalConflictServiceInventoryBootAndSessionBeforeInput(t *testing.T) {
	for _, kind := range []string{"preferences", "primary", "route", "inventory", "effective", "boot", "session", "ca"} {
		t.Run(kind, func(t *testing.T) {
			m, p, req := fixture(t)
			r := plan(t, m, req)
			switch kind {
			case "preferences":
				p.s.Services[0].Proxies = json.RawMessage(`{}`)
			case "primary":
				p.s.PrimaryServices = []string{"new"}
			case "route":
				p.s.PrimaryRoutes[0].Interface = "replaced-route"
			case "inventory":
				p.s.Services = append(p.s.Services, Service{ID: "new"})
			case "effective":
				p.s.EffectiveProxies = json.RawMessage(`{}`)
			default:
				m.hooks.ValidateLive = func(_ context.Context, b Binding) error {
					if b != r.Plan.Binding {
						t.Fatal("binding not exact")
					}
					return errors.New("live " + kind + " replaced")
				}
			}
			if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e == nil || p.writes != 0 {
				t.Fatal("stale plan dispatched", e)
			}
		})
	}
}

func TestReadbackMustBeAppliedAndEffectiveNotWriteEcho(t *testing.T) {
	for _, kind := range []string{"setup", "global", "scoped", "read-error"} {
		t.Run(kind, func(t *testing.T) {
			m, p, req := fixture(t)
			r := plan(t, m, req)
			p.after = func() error {
				switch kind {
				case "setup":
					p.s.Services[0].AppliedProxies = json.RawMessage(`null`)
				case "global":
					p.s.EffectiveProxies = json.RawMessage(`{"HTTPProxy":"other"}`)
				case "scoped":
					var v map[string]json.RawMessage
					_ = json.Unmarshal(p.s.EffectiveProxies, &v)
					v["__SCOPED__"] = json.RawMessage(`{}`)
					p.s.EffectiveProxies, _ = json.Marshal(v)
				case "read-error":
					p.readError = errors.New("readback denied")
				}
				return nil
			}
			result, e := m.Apply(ctx, r.Plan.ID, auth(r))
			if e == nil || result.ProxyVerified || result.State != "unresolved" || p.writes != 1 {
				t.Fatal(result, e)
			}
		})
	}
}

func TestPreDispatchJournalAndClaimFailure(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	p.before = func(Swap) {
		j, e := readJournal(journalPath(m.root, p.s.HostID))
		if e != nil || j.Active["host-proxy"] != r.Plan.ID || j.Records[r.Plan.ID].State != "applying" {
			t.Fatal("I/O before durable fence", e)
		}
	}
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	m2, p2, req2 := fixture(t)
	r2 := plan(t, m2, req2)
	m2.hooks.Claim = func(context.Context, Record) error { return errors.New("resource claim CAS failed") }
	if _, e := m2.Apply(ctx, r2.Plan.ID, auth(r2)); e == nil || p2.writes != 0 {
		t.Fatal(e)
	}
}

func TestPublicationFailureFencesBeforeIOAndAfterRestore(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	m.hooks.Publish = func(context.Context, Record) error { return errors.New("closure write failed") }
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e == nil || p.writes != 0 {
		t.Fatal(e)
	}
	m.hooks.Publish = hooks().Publish
	if result, e := m.Close(ctx, r.Plan.ID); e != nil || !result.RestoreVerified || p.writes != 0 {
		t.Fatal(result, e)
	}
	r = plan(t, m, req)
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	m.hooks.Publish = func(_ context.Context, r Record) error {
		if r.State == "closed" {
			return errors.New("closed publication unavailable")
		}
		return nil
	}
	if _, e := m.Close(ctx, r.Plan.ID); e == nil {
		t.Fatal("failed publication ignored")
	}
	j, e := readJournal(journalPath(m.root, p.s.HostID))
	if e != nil || j.Active["host-proxy"] != r.Plan.ID {
		t.Fatal("lease released before closure publication", e)
	}
	m.hooks.Publish = hooks().Publish
	if _, e = m.Close(ctx, r.Plan.ID); e != nil || p.writes != 2 {
		t.Fatal(e)
	}
}

func TestPhysicalMaterialsAndManualPendingNeverPretendTLS(t *testing.T) {
	m, p, req := fixture(t)
	req.Binding.RuntimeKind = "physical"
	req.Binding.ProxyAddress = "192.0.2.10:54321"
	req.Binding.DeviceID = "phone"
	req.ServiceIDs = nil
	req.DeliveryURL = "https://prepare.example.invalid/material?plan=exact"
	r := plan(t, m, req)
	materials, e := m.Materials(ctx, r.Plan.ID)
	if e != nil {
		t.Fatal(e)
	}
	var profile struct {
		PayloadType    string
		PayloadContent []struct {
			PayloadType    string
			PayloadContent []byte
		}
	}
	if _, e = plist.Unmarshal(materials.Profile, &profile); e != nil || profile.PayloadType != "Configuration" || len(profile.PayloadContent) != 1 || profile.PayloadContent[0].PayloadType != "com.apple.security.root" || !bytes.Equal(profile.PayloadContent[0].PayloadContent, req.CADER) {
		t.Fatal("profile not exact CA only", e)
	}
	if !strings.Contains(materials.GuideHTML, "192.0.2.10") || !strings.Contains(materials.GuideHTML, "restoration remains pending") || materials.Installed || materials.TrustVerified || materials.ProfileSigned {
		t.Fatal(materials)
	}
	result, e := m.Apply(ctx, r.Plan.ID, auth(r))
	if e != nil || result.State != "manual_pending" || p.writes != 0 {
		t.Fatal(result, e)
	}
	if _, e = m.Verify(ctx, r.Plan.ID); !errors.Is(e, ErrManual) {
		t.Fatal(e)
	}
	result, e = m.Close(ctx, r.Plan.ID)
	if !errors.Is(e, ErrManual) || result.State != "restore_pending" || result.RestoreVerified || p.writes != 0 {
		t.Fatal(result, e)
	}
}

func TestNoDefaultServiceInvalidCAAndTamperedJournal(t *testing.T) {
	m, p, req := fixture(t)
	for _, kind := range []string{"omitted", "name", "duplicate", "hash", "der", "disabled", "loopback"} {
		t.Run(kind, func(t *testing.T) {
			r := clone(req)
			p.s = snapshotFixture()
			switch kind {
			case "omitted":
				r.ServiceIDs = nil
			case "name":
				r.ServiceIDs = []string{"Wi-Fi"}
			case "duplicate":
				r.ServiceIDs = []string{"service-uuid", "service-uuid"}
			case "hash":
				r.Binding.CASHA256 = "bad"
			case "der":
				r.CADER = append(r.CADER, 0)
			case "disabled":
				p.s.Services[0].Enabled = false
			case "loopback":
				r.Binding.ProxyAddress = "192.0.2.10:12"
			}
			if _, e := m.Plan(ctx, r); e == nil || p.writes != 0 {
				t.Fatal(e)
			}
		})
	}
	p.s = snapshotFixture()
	r := plan(t, m, req)
	path := journalPath(m.root, p.s.HostID)
	j, _ := readJournal(path)
	v := j.Records[r.Plan.ID]
	v.Plan.Binding.SessionID = "replacement"
	j.Records[r.Plan.ID] = v
	if e := saveJournal(path, j); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Get(ctx, r.Plan.ID); !errors.Is(e, ErrInvalid) {
		t.Fatal("tamper ignored", e)
	}
	if _, e := New(filepath.Join(t.TempDir(), "private"), p, Hooks{}); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	public := t.TempDir()
	if e := os.Chmod(public, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e := New(public, p, hooks()); e == nil {
		t.Fatal("nonprivate lease accepted")
	}
}
