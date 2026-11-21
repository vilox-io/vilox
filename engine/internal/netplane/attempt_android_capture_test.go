package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

func attemptAndroidRouting() AndroidAttemptCaptureRouting {
	return AndroidAttemptCaptureRouting{DeviceID: "android-fixture", PreparationID: "prepared", DNSAddress: "192.0.2.53:53", UnderlyingNetworkHandle: "12345"}
}

// These fixtures test the capture state machine below automatic activation.
// Integration tests use ActivateRun and its real routing/start admission gate.
func activateCaptureFixture(t *testing.T, n *Netplane, workspace, device, run, session, attempt string, client contracts.NetworkEndpointClient) (contracts.Binding, error) {
	t.Helper()
	ctx := t.Context()
	endpoint, err := n.ensureAttemptEndpoint(ctx, workspace, device, run, session, attempt, client)
	if err != nil {
		return contracts.Binding{}, err
	}
	origin, _ := json.Marshal([]string{"definition", client.DefinitionHash, "scope", "scope"})
	saved, err := n.materializeRules(ctx, workspace, string(origin), nil)
	if err != nil {
		return contracts.Binding{}, err
	}
	environment, err := compileNetworkEnvironment(contracts.NetworkEnvironment{})
	if err != nil {
		return contracts.Binding{}, err
	}
	return n.activate(ctx, workspace, device, run, "run", session, attempt, saved.Revision, nil, nil, nil, endpoint, environment)
}

type attemptAndroidRouteProbe struct{ *directRouteProbe }

func (*attemptAndroidRouteProbe) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return map[int]bool{}, nil
}

func attemptAndroidLifecycle(t *testing.T, n *Netplane, workspace string, b contracts.Binding, definition string) {
	t.Helper()
	if err := n.DB.Batch(t.Context(), []store.Doc{
		{Kind: "run", ID: b.OwnerID, Workspace: workspace, Value: contracts.Run{RunID: b.OwnerID, WorkspaceID: workspace, DefinitionHash: definition, Lifecycle: "running", DeviceIDs: []string{b.DeviceID}, AttemptIDs: []string{b.AttemptID}}},
		{Kind: "attempt", ID: b.AttemptID, Workspace: workspace, Value: contracts.Attempt{AttemptID: b.AttemptID, RunID: b.OwnerID, DeviceID: b.DeviceID, DefinitionHash: definition, BindingID: b.BindingID, Lifecycle: "running"}},
	}, "", "", nil); err != nil {
		t.Fatal(err)
	}
}

// This is the real SQLite/listener/reverse-route/carrier/HTTP boundary. The
// native fixture alone supplies deterministic consent and journal facts.
func attemptAndroidCaptureNet(t *testing.T) (*androidCaptureFixture, contracts.Binding) {
	t.Helper()
	f := androidCaptureNet(t)
	f.n.Routes = proxyroute.New(f.n.DB, map[string]proxyroute.Adapter{"android": &attemptAndroidRouteProbe{f.route}}, "capture-engine", f.n.ClaimProxyRoute, f.n.VerifyProxyListener)
	f.native.grantedConsent = true
	for i := range f.native.events {
		raw := `{"kind":"capture_state","facts":{"state":"active"}}`
		f.native.events[i].EventJson, f.native.events[i].Sha256 = raw, digest.Hash([]byte(raw))
	}
	if _, err := f.n.Borrow(t.Context(), "w", f.session.SessionID, f.device.DeviceID, "capture-run"); err != nil {
		t.Fatal(err)
	}
	b, err := activateCaptureFixture(t, f.n, "w", f.device.DeviceID, "capture-run", f.session.SessionID, "capture-attempt", contracts.NetworkEndpointClient{AppID: "dev.fixture.second", DefinitionHash: "frozen-definition", ClientGeneration: "worker-generation"})
	if err != nil {
		t.Fatal(err)
	}
	attemptAndroidLifecycle(t, f.n, "w", b, "frozen-definition")
	return f, b
}

func startAndroidAttempt(t *testing.T, f *androidCaptureFixture, b contracts.Binding) contracts.AndroidNetworkCapture {
	t.Helper()
	c, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting())
	if err != nil || c.State != "running" || c.EventAfter != "1" || c.EventHigh != "1" {
		t.Fatal("attempt did not reach real native running/journal barrier", c, err)
	}
	return c
}

func TestAttemptAndroidCaptureExactOwnershipAndSingleNativeStateMachine(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	f.native.before = func(kind string, _ any) {
		if kind != "prepare" && kind != "start" && kind != "stop" {
			return
		}
		r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
		if err != nil || !r.Pending || r.LastKind != kind {
			t.Error("native dispatch outran FULL intent", r, err)
		}
		var owner androidCaptureOwner
		if _, err := f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner); err != nil || owner.CaptureID != r.Capture.CaptureID {
			t.Error("native dispatch outran device CAS", owner, err)
		}
	}
	c := startAndroidAttempt(t, f, b)
	r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil || r.Ownership.Kind != "attempt" || r.Ownership.EndpointID != b.EndpointID || r.Ownership.Client.AppID != "dev.fixture.second" || len(c.AppIDs) != 1 || c.AppIDs[0] != "dev.fixture.second" || r.Route.RouteID != c.Owner.RouteID || r.Route.AttemptID != b.AttemptID || r.Plan.ProxyAddress == f.session.Address {
		t.Fatal("attempt borrowed manual route/app/identity", r, err)
	}
	resource := captureResource(r)
	if resource.OwnerScope != "attempt" || resource.OwnerID != b.AttemptID || !resource.RequiredForVerdict {
		t.Fatal("attempt retirement obligation missing", resource)
	}
	if _, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", c.CaptureID, "manual-stop", 0); err == nil || f.native.count("stop") != 0 {
		t.Fatal("manual principal borrowed attempt ownership", err)
	}
	seq, _ := f.n.DB.Seq(t.Context())
	if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err != nil {
		t.Fatal(err)
	}
	after, _ := f.n.DB.Seq(t.Context())
	if seq != after {
		t.Fatal("unchanged native read published a self-waking event", seq, after)
	}
	if _, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting()); err != nil || f.native.count("prepare") != 1 || f.native.count("start") != 1 || f.native.count("consent") != 0 {
		t.Fatal("reentry replayed or opened consent", err, f.native.calls)
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
		t.Fatal(err)
	}
	r, err = f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil || r.Capture.State != "closed" || r.Capture.ProofRef == "" || r.Capture.EventAfter != "3" || f.native.count("stop") != 1 {
		t.Fatal("owner released before complete native journal/proof", r, err)
	}
	var owner androidCaptureOwner
	if _, err := f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner); err != nil || owner.CaptureID != "" {
		t.Fatal("proven capture retained device", owner, err)
	}
	f.native.mu.Lock()
	f.native.before = nil
	f.native.mu.Unlock()
	if err := f.n.CloseAttempt(t.Context(), "w", f.session.SessionID, f.device.DeviceID, b.OwnerID, b.AttemptID); err != nil {
		t.Fatal(err)
	}
	next, err := activateCaptureFixture(t, f.n, "w", f.device.DeviceID, b.OwnerID, f.session.SessionID, "next-attempt", r.Ownership.Client)
	if err != nil {
		t.Fatal(err)
	}
	attemptAndroidLifecycle(t, f.n, "w", next, r.Ownership.Client.DefinitionHash)
	newCapture := startAndroidAttempt(t, f, next)
	if newCapture.CaptureID == c.CaptureID || newCapture.Owner.RouteID == c.Owner.RouteID || f.native.count("prepare") != 2 || f.native.count("start") != 2 {
		t.Fatal("next attempt reused the old capture identity", newCapture)
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", next.OwnerID, next.AttemptID, next.BindingID); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureConsentAndMissingRoutingDoNotDispatchStart(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	if _, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, AndroidAttemptCaptureRouting{}); err == nil || f.native.count("prepare") != 0 {
		t.Fatal("missing routing guessed a resolver or handle", err)
	}
	f.native.grantedConsent = false
	c, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting())
	if err == nil || err.Error() != "ANDROID_CAPTURE_CONSENT_REQUIRED" || c.State != "consent_required" || f.native.count("consent") != 0 || f.native.count("start") != 0 {
		t.Fatal("attempt bypassed system VPN consent", c, err)
	}
	if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err == nil {
		t.Fatal("unstarted capture passed observation barrier")
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureLostReceiptsReopenQueriesOriginalIDsOnly(t *testing.T) {
	for _, lost := range []string{"prepare", "start", "stop"} {
		t.Run(lost, func(t *testing.T) {
			f, b := attemptAndroidCaptureNet(t)
			f.native.lostPrepare, f.native.lostStart = lost == "prepare", lost == "start"
			c, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting())
			if lost == "stop" {
				if err != nil {
					t.Fatal(err)
				}
				f.native.mu.Lock()
				f.native.lostStop = true
				f.native.mu.Unlock()
				err = f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
			}
			if err == nil {
				t.Fatal("lost native receipt reported success", lost)
			}
			r, e := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
			if e != nil || r.LastKind != lost || r.Capture.State != "unresolved" || r.Capture.ProofRef != "" {
				t.Fatal("original uncertainty was lost", r, e)
			}
			original, calls := r.LastRequestID, f.native.count(lost)
			if lost == "stop" {
				f.native.mu.Lock()
				f.native.unknownStatus = true
				f.native.mu.Unlock()
				if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err == nil || f.native.count("stop") != 1 {
					t.Fatal("unknown Stop generated a replacement mutation", err)
				}
				f.native.mu.Lock()
				f.native.unknownStatus = false
				f.native.mu.Unlock()
			}
			f.reopen(t)
			beforeStatus := f.native.count("status")
			f.native.mu.Lock()
			f.native.before = func(kind string, q any) {
				if kind == "status" {
					raw, _ := json.Marshal(q)
					var query struct {
						RequestID string `json:"requestId"`
					}
					if err := json.Unmarshal(raw, &query); err != nil || query.RequestID != original {
						t.Error("recovery queried a new native ID", string(raw), err)
					}
				}
			}
			f.native.mu.Unlock()
			got, err := f.n.AndroidCapture.RecoverReadOnly(t.Context())
			if err != nil || len(got) != 1 || f.native.count(lost) != calls || f.native.count("status") != beforeStatus+1 || got[0].CaptureID != c.CaptureID {
				t.Fatal("recovery replayed a native mutation", got, err)
			}
			if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil || f.native.count("prepare") != 1 || f.native.count("start") > 1 || f.native.count("stop") != 1 {
				t.Fatal("cleanup replayed an original operation", err, f.native.calls)
			}
		})
	}
}

func TestAttemptAndroidCaptureJournalFailureKeepsGlobalOwnerAndGap(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	c := startAndroidAttempt(t, f, b)
	f.native.mu.Lock()
	raw := f.native.results[c.CaptureID]
	raw.EventHighWatermark = "3"
	f.native.results[c.CaptureID], f.native.badEvents = raw, true
	f.native.mu.Unlock()
	if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err == nil {
		t.Fatal("uncollected native journal passed barrier")
	}
	r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	if err != nil || r.Capture.EventAfter != "1" || r.Capture.State != "unresolved" || r.Capture.ProofRef != "" || !androidCaptureGap(t, f, b.BindingID) {
		t.Fatal("journal gap became complete", r, err)
	}
	var owner androidCaptureOwner
	if _, err := f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner); err != nil || owner.CaptureID != c.CaptureID {
		t.Fatal("journal failure released global device", owner, err)
	}
	f.native.mu.Lock()
	f.native.badEvents = false
	f.native.mu.Unlock()
	if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err != nil {
		t.Fatal(err)
	}
	if !androidCaptureGap(t, f, b.BindingID) || f.native.count("start") != 1 {
		t.Fatal("readback erased an admitted capture gap or replayed start")
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureChangedDeviceRouteOrClientRejectsObservation(t *testing.T) {
	for _, changed := range []string{"device", "route", "route-platform", "client", "ownerKind"} {
		t.Run(changed, func(t *testing.T) {
			f, b := attemptAndroidCaptureNet(t)
			c := startAndroidAttempt(t, f, b)
			var restore func()
			switch changed {
			case "device":
				d := f.device
				d.ConnectionGeneration = "replacement"
				if err := f.n.DB.Put(t.Context(), "device", d.DeviceID, "", d); err != nil {
					t.Fatal(err)
				}
				restore = func() { _ = f.n.DB.Put(t.Context(), "device", d.DeviceID, "", f.device) }
			case "route", "route-platform":
				var old contracts.ProxyRoute
				_, _ = f.n.DB.Get(t.Context(), "proxy_route", c.Owner.RouteID, &old)
				v := old
				v.ProxyAddress = "127.0.0.1:19281"
				if changed == "route-platform" {
					v.Platform = "ios"
				}
				if err := f.n.DB.Put(t.Context(), "proxy_route", v.RouteID, "w", v); err != nil {
					t.Fatal(err)
				}
				restore = func() { _ = f.n.DB.Put(t.Context(), "proxy_route", old.RouteID, "w", old) }
			case "client":
				var old contracts.NetworkAttemptEndpoint
				_, _ = f.n.DB.Get(t.Context(), "network_endpoint", b.EndpointID, &old)
				v := old
				v.ClientGeneration = "other-worker"
				if err := f.n.DB.Put(t.Context(), "network_endpoint", v.EndpointID, "w", v); err != nil {
					t.Fatal(err)
				}
				restore = func() { _ = f.n.DB.Put(t.Context(), "network_endpoint", old.EndpointID, "w", old) }
			case "ownerKind":
				old, _, _ := f.n.AndroidCapture.record(t.Context(), "w", c.CaptureID)
				v := old
				v.Ownership.Kind = ""
				if err := f.n.DB.Put(t.Context(), "android_capture", c.CaptureID, "w", v); err != nil {
					t.Fatal(err)
				}
				restore = func() { _ = f.n.DB.Put(t.Context(), "android_capture", c.CaptureID, "w", old) }
			}
			before := f.native.count("status")
			if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err == nil || f.native.count("status") != before {
				t.Fatal("changed identity queried/rebound old native capture", err)
			}
			restore()
			if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAttemptAndroidCaptureUnknownStatusNeverReplaysOrReleases(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	c := startAndroidAttempt(t, f, b)
	f.native.mu.Lock()
	f.native.unknownStatus = true
	f.native.mu.Unlock()
	if err := f.n.SyncAttemptCapture(t.Context(), "w", b.BindingID); err == nil {
		t.Fatal("unknown native status passed barrier")
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err == nil || f.native.count("stop") != 0 {
		t.Fatal("unknown operation authorized stop/release", err)
	}
	var owner androidCaptureOwner
	_, _ = f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner)
	if owner.CaptureID != c.CaptureID || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
		t.Fatal("unknown capture lost its global device occupation", owner)
	}
	d := f.device
	d.DeviceID, d.PreparationID = "independent-device", "independent-preparation"
	session := f.neighbor(t, f.n, d, 19382)
	other, err := f.n.AndroidCapture.Prepare(t.Context(), f.p, "w", session.SessionID, "other-device-prepare", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
	if err != nil || other.State != "prepared" {
		t.Fatal("unknown attempt blocked another device", other, err)
	}
	if _, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", other.CaptureID, "other-device-stop", 0); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureReadDeadlineDoesNotChangeNativeMutationCount(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	startAndroidAttempt(t, f, b)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.n.SyncAttemptCapture(ctx, "w", b.BindingID); !errors.Is(err, context.Canceled) || f.native.count("prepare") != 1 || f.native.count("start") != 1 {
		t.Fatal("cancelled observation was complete or redispatched", err)
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureCrossWorkspaceDeviceOwnerExcludesSecondEngineMutex(t *testing.T) {
	f := androidCaptureNet(t)
	f.native.grantedConsent = true
	next := New(f.n.DB, f.n.Evidence)
	next.Routes = proxyroute.New(next.DB, map[string]proxyroute.Adapter{"android": &attemptAndroidRouteProbe{&directRouteProbe{}}}, "capture-engine", next.ClaimProxyRoute, next.VerifyProxyListener)
	if err := next.ConfigureAndroidCapture(AndroidCaptureConfig{Adapter: f.adapter, EngineInstance: "capture-engine"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	ws := contracts.Workspace{WorkspaceID: "other-project", Apps: map[string]string{"android": "dev.fixture.second"}, AllowedApps: map[string][]string{}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err := next.DB.Put(t.Context(), "workspace", ws.WorkspaceID, ws.WorkspaceID, ws); err != nil {
		t.Fatal(err)
	}
	session, err := next.Open(t.Context(), Session{WorkspaceID: ws.WorkspaceID, DeviceID: f.device.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "other-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.PrepareProxyRoute(t.Context(), ws.WorkspaceID, session.SessionID, f.device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 19381}); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Borrow(t.Context(), ws.WorkspaceID, session.SessionID, f.device.DeviceID, "other-run"); err != nil {
		t.Fatal(err)
	}
	second, err := activateCaptureFixture(t, next, ws.WorkspaceID, f.device.DeviceID, "other-run", session.SessionID, "other-attempt", contracts.NetworkEndpointClient{AppID: "dev.fixture.second", DefinitionHash: "other-definition", ClientGeneration: "other-worker"})
	if err != nil {
		t.Fatal(err)
	}
	attemptAndroidLifecycle(t, next, ws.WorkspaceID, second, "other-definition")
	c := f.prepare(t, "manual-owner-prepare")
	c, err = f.n.AndroidCapture.Start(t.Context(), f.p, "w", c.CaptureID, "manual-owner-start")
	if err != nil {
		t.Fatal(err)
	}
	// A second project legitimately acquires its own preparation record. This
	// cannot overwrite the separately indexed native device owner.
	d := f.device
	d.PreparationID = "other-project-preparation"
	prep := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: ws.WorkspaceID, DeviceID: d.DeviceID, State: "completed", CandidateDevice: d}
	if err := next.DB.Put(t.Context(), "preparation", prep.PreparationID, ws.WorkspaceID, prep); err != nil {
		t.Fatal(err)
	}
	if err := next.DB.Put(t.Context(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if err := f.registry.Bind(d, f.agent); err != nil {
		t.Fatal(err)
	}
	routing := attemptAndroidRouting()
	routing.PreparationID = d.PreparationID
	if _, err := next.AndroidCapture.StartAttempt(t.Context(), ws.WorkspaceID, second.OwnerID, second.AttemptID, second.BindingID, routing); err == nil || err.Error() != "ANDROID_CAPTURE_DEVICE_BUSY" || f.native.count("prepare") != 1 {
		t.Fatal("second workspace/mutex stole the global device owner", err)
	}
	var owner androidCaptureOwner
	if _, err := f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner); err != nil || owner.CaptureID != c.CaptureID || owner.WorkspaceID != "w" {
		t.Fatal(owner, err)
	}
	if _, err := f.n.AndroidCapture.Stop(t.Context(), f.p, "w", c.CaptureID, "manual-owner-stop", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := next.AndroidCapture.StartAttempt(t.Context(), ws.WorkspaceID, second.OwnerID, second.AttemptID, second.BindingID, routing); err != nil || f.native.count("prepare") != 2 {
		t.Fatal("proven owner release did not admit next workspace", err)
	}
	if err := next.AndroidCapture.CloseAttempt(t.Context(), ws.WorkspaceID, second.OwnerID, second.AttemptID, second.BindingID); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureProofCommitFailureCannotReleaseDeviceOrCloseRoute(t *testing.T) {
	f, b := attemptAndroidCaptureNet(t)
	c := startAndroidAttempt(t, f, b)
	_, err := f.n.DB.DB.ExecContext(t.Context(), `CREATE TRIGGER attempt_capture_proof_failure BEFORE UPDATE ON docs WHEN NEW.kind='android_capture' AND json_extract(NEW.body,'$.capture.state')='closed' BEGIN SELECT RAISE(ABORT,'fixture proof FULL failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err == nil {
		t.Fatal("proof transaction failure reported success")
	}
	var owner androidCaptureOwner
	_, _ = f.n.DB.Get(t.Context(), "android_capture_owner", f.device.DeviceID, &owner)
	var route contracts.ProxyRoute
	_, _ = f.n.DB.Get(t.Context(), "proxy_route", c.Owner.RouteID, &route)
	if owner.CaptureID != c.CaptureID || route.State != "ready" || f.native.count("stop") != 1 {
		t.Fatal("native closed receipt escaped rolled-back proof", owner, route)
	}
	if _, err := f.n.DB.DB.ExecContext(t.Context(), "DROP TRIGGER attempt_capture_proof_failure"); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	if _, err := f.n.AndroidCapture.RecoverReadOnly(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil || f.native.count("stop") != 1 {
		t.Fatal("recovery repeated stop", err)
	}
	var closure contracts.ResourceClosure
	if _, err := f.n.DB.Get(t.Context(), "closure", c.ResourceID, &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" {
		t.Fatal(closure, err)
	}
}

func TestAttemptAndroidCaptureConcurrentManualAttemptSharesDeviceCAS(t *testing.T) {
	f := androidCaptureNet(t)
	f.native.grantedConsent = true
	next := New(f.n.DB, f.n.Evidence)
	next.Routes = proxyroute.New(next.DB, map[string]proxyroute.Adapter{"android": &attemptAndroidRouteProbe{&directRouteProbe{}}}, "capture-engine", next.ClaimProxyRoute, next.VerifyProxyListener)
	if err := next.ConfigureAndroidCapture(AndroidCaptureConfig{Adapter: f.adapter, EngineInstance: "capture-engine"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	session := f.neighbor(t, next, f.device, 19381)
	if _, err := next.Borrow(t.Context(), "w", session.SessionID, f.device.DeviceID, "competing-run"); err != nil {
		t.Fatal(err)
	}
	b, err := activateCaptureFixture(t, next, "w", f.device.DeviceID, "competing-run", session.SessionID, "competing-attempt", contracts.NetworkEndpointClient{AppID: "dev.fixture.app", DefinitionHash: "definition", ClientGeneration: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	attemptAndroidLifecycle(t, next, "w", b, "definition")
	gate, start := make(chan struct{}), make(chan struct{})
	f.native.mu.Lock()
	f.native.prepareGate = gate
	f.native.mu.Unlock()
	type outcome struct {
		kind    string
		capture contracts.AndroidNetworkCapture
		err     error
	}
	out := make(chan outcome, 2)
	go func() {
		<-start
		c, err := f.n.AndroidCapture.Prepare(t.Context(), f.p, "w", f.session.SessionID, "competing-manual", []string{"dev.fixture.app"}, "192.0.2.53:53", "12345")
		out <- outcome{"manual", c, err}
	}()
	go func() {
		<-start
		c, err := next.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting())
		out <- outcome{"attempt", c, err}
	}()
	close(start)
	loser := <-out
	close(gate)
	winner := <-out
	if loser.err == nil || winner.err != nil || f.native.count("prepare") != 1 {
		t.Fatal("independent mutexes admitted both device owners", loser, winner, f.native.count("prepare"))
	}
	if winner.kind == "manual" {
		_, err = f.n.AndroidCapture.Stop(t.Context(), f.p, "w", winner.capture.CaptureID, "competing-manual-stop", 0)
	} else {
		err = next.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestAttemptAndroidCaptureCancellationJoinsPrepareAndStartAdmission(t *testing.T) {
	for _, stage := range []string{"before-prepare", "after-prepare", "lost-start"} {
		t.Run(stage, func(t *testing.T) {
			f, b := attemptAndroidCaptureNet(t)
			cancelRun := func() {
				var run contracts.Run
				if _, err := f.n.DB.Get(t.Context(), "run", b.OwnerID, &run); err != nil {
					t.Error(err)
					return
				}
				run.CancelRequested = true
				if err := f.n.DB.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
					t.Error(err)
				}
			}
			if stage == "before-prepare" {
				cancelRun()
			}
			f.native.mu.Lock()
			f.native.lostStart = stage == "lost-start"
			f.native.before = func(kind string, _ any) {
				if stage == "after-prepare" && kind == "prepare" || stage == "lost-start" && kind == "start" {
					cancelRun()
				}
			}
			f.native.mu.Unlock()
			c, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting())
			if err == nil {
				t.Fatal("cancelled attempt reached Worker capture readiness", c)
			}
			if stage == "before-prepare" {
				if f.native.count("prepare") != 0 || f.native.count("start") != 0 {
					t.Fatal("cancelled run dispatched capture", f.native.calls)
				}
				return
			}
			if stage == "after-prepare" && (f.native.count("prepare") != 1 || f.native.count("start") != 0) {
				t.Fatal("Start reused Prepare's stale run revision", f.native.calls)
			}
			r, err := f.n.AndroidCapture.attemptRecord(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID)
			if err != nil {
				t.Fatal(err)
			}
			original := r.LastRequestID
			if stage == "lost-start" {
				if r.LastKind != "start" || !r.Pending || r.Capture.State != "unresolved" || f.native.count("start") != 1 {
					t.Fatal("accepted/lost Start was recast as unattempted", r)
				}
				if _, err := f.n.AndroidCapture.StartAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, attemptAndroidRouting()); err == nil || f.native.count("start") != 1 {
					t.Fatal("cancel reentry replayed Start", err)
				}
				f.native.mu.Lock()
				f.native.before = func(kind string, q any) {
					if kind != "status" {
						return
					}
					raw, _ := json.Marshal(q)
					var query struct {
						RequestID string `json:"requestId"`
					}
					if err := json.Unmarshal(raw, &query); err != nil || query.RequestID != original {
						t.Error("cancel cleanup did not query original Start", string(raw), err)
					}
				}
				f.native.mu.Unlock()
			}
			if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil || f.native.count("stop") != 1 {
				t.Fatal("cancel prevented exact original capture cleanup", err)
			}
		})
	}
}

func TestAttemptAndroidCaptureSyncRejectsLaterUnknownOrAdmittedStop(t *testing.T) {
	for _, later := range []string{"unknown", "stop"} {
		t.Run(later, func(t *testing.T) {
			f, b := attemptAndroidCaptureNet(t)
			c := startAndroidAttempt(t, f, b)
			r, _, err := f.n.AndroidCapture.record(t.Context(), "w", c.CaptureID)
			if err != nil {
				t.Fatal(err)
			}
			// First reader has a genuine active receipt. Before its final
			// ledger check a second native operation publishes a newer fact.
			if _, err := f.n.AndroidCapture.status(t.Context(), "w", c.CaptureID, r.LastRequestID); err != nil {
				t.Fatal(err)
			}
			f.native.mu.Lock()
			f.native.unknownStatus, f.native.lostStop = later == "unknown", later == "stop"
			f.native.mu.Unlock()
			if later == "unknown" {
				if _, err := f.n.AndroidCapture.status(t.Context(), "w", c.CaptureID, r.LastRequestID); err != nil {
					t.Fatal(err)
				}
			} else if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err == nil {
				t.Fatal("lost Stop receipt reported success")
			}
			f.n.mu.Lock()
			err = f.n.AndroidCapture.confirmAttemptSyncLocked(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID, r.LastRequestID)
			f.n.mu.Unlock()
			if err == nil {
				t.Fatal("earlier running receipt masked newer ledger uncertainty", later)
			}
			f.native.mu.Lock()
			f.native.unknownStatus = false
			f.native.mu.Unlock()
			if err := f.n.AndroidCapture.CloseAttempt(t.Context(), "w", b.OwnerID, b.AttemptID, b.BindingID); err != nil || f.native.count("start") != 1 || f.native.count("stop") != 1 {
				t.Fatal("read interleaving caused native replay", err)
			}
		})
	}
}
