package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

func automaticCaptureClient() contracts.NetworkEndpointClient {
	return contracts.NetworkEndpointClient{AppID: "dev.fixture.second", DefinitionHash: "automatic-definition", ClientGeneration: "automatic-worker"}
}

func automaticCaptureRules() []Rule {
	return []Rule{{ID: "automatic", Path: "/automatic", Action: "mock", Status: 200, Body: "automatic capture"}}
}

// Production registration precedes public activation. Unlike the lower-level
// state machine fixture this never supplies routing or calls StartAttempt.
func automaticAndroidCaptureNet(t *testing.T) *androidCaptureFixture {
	t.Helper()
	f := androidCaptureNet(t)
	f.n.Routes = proxyroute.New(f.n.DB, map[string]proxyroute.Adapter{"android": &attemptAndroidRouteProbe{f.route}}, "capture-engine", f.n.ClaimProxyRoute, f.n.VerifyProxyListener)
	f.native.grantedConsent = true
	for i := range f.native.events {
		raw := `{"kind":"capture_state","facts":{"state":"active"}}`
		f.native.events[i].EventJson, f.native.events[i].Sha256 = raw, digest.Hash([]byte(raw))
	}
	if _, err := f.n.Borrow(t.Context(), "w", f.session.SessionID, f.device.DeviceID, "automatic-run"); err != nil {
		t.Fatal(err)
	}
	client := automaticCaptureClient()
	attemptAndroidLifecycle(t, f.n, "w", contracts.Binding{DeviceID: f.device.DeviceID, OwnerID: "automatic-run", AttemptID: "automatic-attempt"}, client.DefinitionHash)
	return f
}

func activateAutomaticCapture(ctx context.Context, f *androidCaptureFixture) (contracts.Binding, error) {
	return f.n.ActivateRun(ctx, "w", f.device.DeviceID, "automatic-run", f.session.SessionID, "automatic-attempt", automaticCaptureClient(), "scope", automaticCaptureRules(), contracts.NetworkEnvironment{})
}

func automaticCaptureEndpoint(t *testing.T, f *androidCaptureFixture, b contracts.Binding) *attemptEndpoint {
	t.Helper()
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	l := f.n.listeners[f.session.SessionID]
	if l == nil || l.endpoints[b.AttemptID] == nil {
		t.Fatal("actual endpoint unavailable", b)
	}
	return l.endpoints[b.AttemptID]
}

func retainedAutomaticCapture(t *testing.T, f *androidCaptureFixture, b contracts.Binding, e *attemptEndpoint) {
	t.Helper()
	select {
	case <-e.done:
		t.Fatal("unknown capture closed the actual proxy listener")
	default:
	}
	f.n.mu.Lock()
	current := e.current
	f.n.mu.Unlock()
	if current == nil || current.ctx.Err() != nil {
		t.Fatal("unknown capture cancelled its actual producer")
	}
	var route contracts.ProxyRoute
	if _, err := f.n.DB.Get(t.Context(), "proxy_route", e.info.RouteID, &route); err != nil || route.State != "ready" {
		t.Fatal("unknown capture retired its route", route, err)
	}
	var binding contracts.Binding
	if _, err := f.n.DB.Get(t.Context(), "binding", b.BindingID, &binding); err != nil || binding.State != "active" || !binding.Ready {
		t.Fatal("unknown capture sealed its binding", binding, err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := f.n.DB.Get(t.Context(), "network_endpoint", b.EndpointID, &endpoint); err != nil || endpoint.State != "unresolved" {
		t.Fatal("unknown capture did not retain a durable endpoint fence", endpoint, err)
	}
	connection, err := net.DialTimeout("tcp", e.info.HostAddress, time.Second)
	if err != nil {
		t.Fatal("retained listener socket is unavailable", err)
	}
	_ = connection.Close()
}

func TestAutomaticAndroidCapturePublicActivationPrecedesRealConsumer(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil || attemptRunning(r.Capture) != nil || f.native.count("routing") != 1 || f.native.count("prepare") != 1 || f.native.count("start") != 1 || f.native.count("consent") != 0 {
		t.Fatal("public activation returned before native capture admission", r, err)
	}
	var attempt contracts.Attempt
	_, _ = f.n.DB.Get(t.Context(), "attempt", b.AttemptID, &attempt)
	attempt.BindingID = b.BindingID
	if err := f.n.DB.Put(t.Context(), "attempt", b.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	s := f.session
	s.Address = runAddress(t, f.n, b)
	client := proxyClient(t, s)
	defer client.CloseIdleConnections()
	if text := proxyText(t, client, "/automatic"); text != "automatic capture" {
		t.Fatal(text)
	}
	value, err := f.n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(1), TimeoutMs: networkNumber(0)})
	if err != nil || value.Count != 1 || !value.Complete || f.native.count("status") < 1 {
		t.Fatal("actual consumer did not use the automatic capture barrier", value, err)
	}
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticAndroidCaptureRetiresNativeJournalBeforeListenerProducerAndRoute(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	e := automaticCaptureEndpoint(t, f, b)
	var mu sync.Mutex
	order := []string{}
	f.native.mu.Lock()
	f.native.before = func(kind string, _ any) {
		if kind != "stop" && kind != "events" {
			return
		}
		select {
		case <-e.done:
			t.Error("listener closed before native Stop/journal", kind)
		default:
		}
		var binding contracts.Binding
		if _, err := f.n.DB.Get(t.Context(), "binding", b.BindingID, &binding); err != nil || binding.State != "active" {
			t.Error("producer sealed before native journal", binding, err)
		}
		var route contracts.ProxyRoute
		if _, err := f.n.DB.Get(t.Context(), "proxy_route", e.info.RouteID, &route); err != nil || route.State != "ready" {
			t.Error("route closed before native journal", route, err)
		}
		mu.Lock()
		order = append(order, kind)
		mu.Unlock()
	}
	f.native.mu.Unlock()
	f.route.closing = func() error {
		r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
		if err != nil || r.Capture.State != "closed" || r.Capture.EventAfter != "3" || r.Capture.ProofRef == "" {
			t.Error("route close outran durable native proof", r, err)
		}
		select {
		case <-e.done:
		default:
			t.Error("route closed before endpoint listener")
		}
		var binding contracts.Binding
		if _, err := f.n.DB.Get(t.Context(), "binding", b.BindingID, &binding); err != nil || binding.State != "sealed" {
			t.Error("route closed before producer proof", binding, err)
		}
		mu.Lock()
		order = append(order, "route")
		mu.Unlock()
		return nil
	}
	defer func() { f.route.closing = nil }()
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(order) != 3 || order[0] != "stop" || order[1] != "events" || order[2] != "route" {
		t.Error("wrong retirement order", order)
	}
	mu.Unlock()
}

func TestAutomaticAndroidCaptureUnknownStopRetainsResourcesThroughCloseRun(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	e := automaticCaptureEndpoint(t, f, b)
	f.native.mu.Lock()
	f.native.lostStop, f.native.unknownStatus = true, true
	f.native.mu.Unlock()
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err == nil {
		t.Fatal("lost Stop reported closure")
	}
	retainedAutomaticCapture(t, f, b, e)
	if _, err := f.n.CloseRun(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID); err == nil {
		t.Fatal("CloseRun erased unresolved native capture")
	}
	retainedAutomaticCapture(t, f, b, e)
	if f.native.count("stop") != 1 {
		t.Fatal("CloseRun replayed native Stop")
	}
	f.native.mu.Lock()
	f.native.unknownStatus = false
	f.native.mu.Unlock()
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil || f.native.count("stop") != 1 {
		t.Fatal("original Stop reconciliation did not close", err)
	}
	select {
	case <-e.done:
	default:
		t.Fatal("proven Stop did not retire endpoint listener")
	}
}

func TestAutomaticAndroidCaptureClosedReceiptWithoutFinalJournalRetainsResources(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	e := automaticCaptureEndpoint(t, f, b)
	f.native.mu.Lock()
	f.native.badEvents = true
	f.native.mu.Unlock()
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err == nil {
		t.Fatal("native closed receipt bypassed missing journal bytes")
	}
	retainedAutomaticCapture(t, f, b, e)
	r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil || r.Capture.NativeResult.State != "closed" || r.Capture.EventAfter != "1" || r.Capture.ProofRef != "" {
		t.Fatal("journal gap manufactured closure proof", r, err)
	}
	f.native.mu.Lock()
	f.native.badEvents = false
	f.native.mu.Unlock()
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil || f.native.count("stop") != 1 {
		t.Fatal("journal readback replayed Stop", err)
	}
}

func TestAutomaticAndroidCaptureShutdownPreservesOnlyUnconfirmedDevice(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	e := automaticCaptureEndpoint(t, f, b)
	d := f.device
	d.DeviceID, d.PreparationID = "other-device", "other-preparation"
	other := f.neighbor(t, f.n, d, 19382)
	f.native.mu.Lock()
	f.native.lostStop, f.native.unknownStatus = true, true
	f.native.mu.Unlock()
	if err := f.n.Close(); err == nil {
		t.Fatal("shutdown hid a still-active native capture")
	}
	retainedAutomaticCapture(t, f, b, e)
	var route contracts.ProxyRoute
	if _, err := f.n.DB.Get(t.Context(), "proxy_route", other.RouteID, &route); err != nil || route.State != "closed" {
		t.Fatal("unconfirmed neighbor prevented independent device cleanup", route, err)
	}
	f.native.mu.Lock()
	f.native.unknownStatus = false
	f.native.mu.Unlock()
	if err := f.n.Close(); err != nil || f.native.count("stop") != 1 {
		t.Fatal("shutdown retry replayed Stop or lost original proof", err)
	}
}

func TestAutomaticAndroidCaptureReentryUsesOriginalBindingAndFrozenRouting(t *testing.T) {
	for _, lost := range []string{"prepare", "start"} {
		t.Run(lost, func(t *testing.T) {
			f := automaticAndroidCaptureNet(t)
			f.native.lostPrepare, f.native.lostStart = lost == "prepare", lost == "start"
			b, err := activateAutomaticCapture(t.Context(), f)
			if err == nil {
				t.Fatal("lost mutation reply reported readiness")
			}
			r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
			if err != nil {
				t.Fatal(err)
			}
			original := r.LastRequestID
			f.native.mu.Lock()
			f.native.routingError, f.native.unknownStatus = true, true
			f.native.routingHandle, f.native.routingDNS = "54321", "192.0.2.54:53"
			f.native.before = func(kind string, q any) {
				if kind != "status" {
					return
				}
				body, _ := json.Marshal(q)
				var query struct {
					RequestID string `json:"requestId"`
				}
				if err := json.Unmarshal(body, &query); err != nil || query.RequestID != original {
					t.Error("reentry queried a replacement ID", string(body), err)
				}
			}
			f.native.mu.Unlock()
			repeated, err := activateAutomaticCapture(t.Context(), f)
			if err == nil || repeated.BindingID != b.BindingID || f.native.count("routing") != 1 || f.native.count("prepare") != 1 || f.native.count("start") > 1 {
				t.Fatal("unknown reentry replaced binding/plan or replayed a mutation", repeated, err)
			}
			f.native.mu.Lock()
			f.native.unknownStatus, f.native.before = false, nil
			f.native.mu.Unlock()
			repeated, err = activateAutomaticCapture(t.Context(), f)
			if err != nil || repeated.BindingID != b.BindingID || f.native.count("routing") != 1 || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
				t.Fatal("original-ID proof did not resume same binding", repeated, err)
			}
			if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type manualOnlyCaptureAdapter struct {
	providers.NetworkCaptureAdapter
}

func TestAutomaticAndroidCaptureMissingCapabilitiesRoutingAndConsentAreExplicit(t *testing.T) {
	for _, missing := range []string{"service", "routing-adapter", "routing-reply", "consent"} {
		t.Run(missing, func(t *testing.T) {
			f := automaticAndroidCaptureNet(t)
			switch missing {
			case "service":
				f.n.AndroidCapture = nil
			case "routing-adapter":
				f.n.AndroidCapture.config.Adapter = manualOnlyCaptureAdapter{f.adapter}
			case "routing-reply":
				f.native.routingError = true
			case "consent":
				f.native.grantedConsent = false
			}
			b, err := activateAutomaticCapture(t.Context(), f)
			if err == nil || b.BindingID == "" || f.native.count("start") != 0 || f.native.count("consent") != 0 {
				t.Fatal("unsupported automatic capture silently passed activation", missing, b, err)
			}
			if missing != "consent" && f.native.count("prepare") != 0 {
				t.Fatal("routing failure dispatched native capture")
			}
			if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
				t.Fatal("failed activation resources could not close", err)
			}
		})
	}
}

func TestAutomaticAndroidCaptureRoutingSnapshotAndCancellationCannotAuthorizeNewMutation(t *testing.T) {
	for _, changed := range []string{"preparation", "cancel-before", "cancel-routing", "cancel-prepare"} {
		t.Run(changed, func(t *testing.T) {
			f := automaticAndroidCaptureNet(t)
			cancelRun := func() {
				var run contracts.Run
				_, _ = f.n.DB.Get(t.Context(), "run", "automatic-run", &run)
				run.CancelRequested = true
				if err := f.n.DB.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
					t.Error(err)
				}
			}
			if changed == "cancel-before" {
				cancelRun()
			}
			f.native.before = func(kind string, _ any) {
				if kind == "routing" && changed == "preparation" {
					d := f.device
					d.PreparationID = "replacement-preparation"
					if err := f.n.DB.Put(t.Context(), "device", d.DeviceID, "", d); err != nil {
						t.Error(err)
					}
				} else if kind == "routing" && changed == "cancel-routing" || kind == "prepare" && changed == "cancel-prepare" {
					cancelRun()
				}
			}
			b, err := activateAutomaticCapture(t.Context(), f)
			if err == nil || f.native.count("start") != 0 {
				t.Fatal("changed routing/cancelled attempt admitted native Start", b, err)
			}
			want := 0
			if changed == "cancel-prepare" {
				want = 1
			}
			if f.native.count("prepare") != want {
				t.Fatal("new generation/cancellation reused a stale routing/read grant", changed, f.native.count("prepare"))
			}
			if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAutomaticAndroidCaptureChangedProgramCannotReplaceItsBinding(t *testing.T) {
	f := automaticAndroidCaptureNet(t)
	b, err := activateAutomaticCapture(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := f.n.ActivateRun(t.Context(), "w", b.DeviceID, b.OwnerID, b.SessionID, b.AttemptID, automaticCaptureClient(), "scope", []Rule{{ID: "changed", Action: "pass"}}, contracts.NetworkEnvironment{})
	if err == nil || repeated.BindingID != b.BindingID || f.native.count("routing") != 1 || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
		t.Fatal("same attempt changed its frozen binding/program", repeated, err)
	}
	if err := f.n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticCaptureLeavesNonAndroidActivationSemanticsUnchanged(t *testing.T) {
	n, s, d, _ := routeNet(t)
	prepareDirect(t, n, s, d)
	if _, err := n.Borrow(t.Context(), "w", s.SessionID, d.DeviceID, "non-android-run"); err != nil {
		t.Fatal(err)
	}
	first, err := n.ActivateRun(t.Context(), "w", d.DeviceID, "non-android-run", s.SessionID, "non-android-attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := n.ActivateRun(t.Context(), "w", d.DeviceID, "non-android-run", s.SessionID, "non-android-attempt", endpointTestClient(), "", []Rule{{ID: "next", Action: "pass"}}, contracts.NetworkEnvironment{})
	if err != nil || first.BindingID == second.BindingID {
		t.Fatal("non-Android activation acquired Android reentry semantics", first, second, err)
	}
	if _, err := n.CloseRun(t.Context(), "w", s.SessionID, d.DeviceID, "non-android-run"); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticCaptureLeavesNonAndroidFailedRouteClosureSemanticsUnchanged(t *testing.T) {
	n, s, d, probe := routeNet(t)
	prepareDirect(t, n, s, d)
	if _, err := n.Borrow(t.Context(), "w", s.SessionID, d.DeviceID, "non-android-run"); err != nil {
		t.Fatal(err)
	}
	b, err := n.ActivateRun(t.Context(), "w", d.DeviceID, "non-android-run", s.SessionID, "non-android-attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	e := n.listeners[s.SessionID].endpoints[b.AttemptID]
	probe.closing = func() error { return errors.New("fixture-unconfirmed-carrier-close") }
	err = n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID)
	if err == nil {
		t.Fatal("failed carrier closure was accepted")
	}
	select {
	case <-e.done:
	default:
		t.Fatal("non-Android route failure retained the endpoint listener", err)
	}
	probe.closing = nil
	if err := n.CloseAttempt(t.Context(), "w", b.SessionID, b.DeviceID, b.OwnerID, b.AttemptID); err != nil {
		t.Fatal(err)
	}
}
