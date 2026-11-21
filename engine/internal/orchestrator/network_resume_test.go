package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

// Exercises real ownership and proxy transitions in
// an isolated store. These are contract tests, not mobile-device acceptance.
func borrowedNetwork(t *testing.T) (*Orchestrator, contracts.Run, contracts.Hold, contracts.NetworkSession) {
	o, r, h, s, _ := managedNetworkFixture(t, nil)
	return o, r, h, s
}
func managedNetworkFixture(t *testing.T, wrap func(*testdevice.Provider) providers.Provider) (*Orchestrator, contracts.Run, contracts.Hold, contracts.NetworkSession, *testdevice.Provider) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { provider.Close() })
	var driver providers.Provider = provider
	if wrap != nil {
		driver = wrap(provider)
	}
	a := authority.New(db, ev, []providers.Provider{driver})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal("prepare managed native carrier", err)
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() { n.Close() })
	o := &Orchestrator{Store: db, Authority: a, Auth: authz.New(db), Net: n}
	configureManagedNetworkCapture(t, o)
	run := contracts.Run{RunID: "borrower", WorkspaceID: "w", DefinitionHash: "definition", DeviceIDs: []string{"fake-device"}, Lifecycle: "running", Assignments: []contracts.RunCellAssignment{{CellID: "borrower-cell", DeviceID: "fake-device", State: "pending", AttemptIDs: []string{}}}}
	if err = db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", run.DeviceIDs[0], run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	session, err := n.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: hold.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "manual", Action: "mock", Status: 200, Body: "before"}}})
	if err != nil {
		t.Fatal(err)
	}
	run.NetworkSessions = map[string]string{hold.DeviceID: session.SessionID}
	if err = db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": &managedRouteProbe{}}, "fixture", n.ClaimProxyRoute, n.VerifyProxyListener)
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.PrepareProxyRoute(ctx, "w", session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
		t.Fatal(err)
	}
	if _, err = n.Borrow(ctx, "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	attempt := registerManagedNetworkAttempt(t, o, run, hold, "attempt")
	binding, err := n.ActivateRun(ctx, "w", hold.DeviceID, run.RunID, session.SessionID, attempt.AttemptID, contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: run.DefinitionHash, ClientGeneration: hold.HoldID}, "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	attempt.BindingID = binding.BindingID
	if err := db.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if _, err = n.CloseRun(ctx, "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	if err := o.retireAttemptOperations(ctx, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "run", run.RunID, &run); err != nil {
		t.Fatal(err)
	}
	return o, run, hold, session, provider
}

func releaseBorrower(t *testing.T, o *Orchestrator, hold contracts.Hold) {
	t.Helper()
	if err := o.retireDeviceExecution(context.Background(), "w", hold); err != nil {
		t.Fatal(err)
	}
	if err := o.Authority.Release(context.Background(), "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkResumeRejectsUnsealedOrUnclosedBorrower(t *testing.T) {
	for _, reason := range []string{"unsealed", "active-hold", "unknown", "unproven-reference", "critical-source"} {
		t.Run(reason, func(t *testing.T) {
			o, run, hold, session := borrowedNetwork(t)
			ctx := context.Background()
			if reason != "active-hold" {
				releaseBorrower(t, o, hold)
			}
			if reason != "unsealed" {
				run.SealedAt = store.Now()
				if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
					t.Fatal(err)
				}
			}
			var old contracts.NativeInput
			if reason == "unknown" || reason == "unproven-reference" {
				old = contracts.NativeInput{InputID: "historical-unknown", DeviceID: hold.DeviceID, OwnerID: run.RunID, Settlement: "interrupted"}
				if reason == "unproven-reference" {
					old.ReleaseProofRef = "nonempty-is-not-proof"
				}
				if err := o.Store.Put(ctx, "input", old.InputID, "w", old); err != nil {
					t.Fatal(err)
				}
			}
			if reason == "critical-source" {
				resource := contracts.ResourceClosure{ResourceID: "still-live", OwnerID: run.RunID, DeviceID: hold.DeviceID, Critical: true, Status: "pending"}
				if err := o.Store.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
					t.Fatal(err)
				}
			}
			var before contracts.NetworkSession
			if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &before); err != nil {
				t.Fatal(err)
			}
			if _, err := o.restoreOwnedNetwork(ctx, "w", before); err == nil || err.Error() != "CRITICAL_RESOURCE_UNRESOLVED" {
				t.Fatal("unclosed borrower restored", reason, err)
			}
			var after contracts.NetworkSession
			if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &after); err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("rejected resume changed manual session", after, err)
			}
			if old.InputID != "" {
				var input contracts.NativeInput
				if _, err := o.Store.Get(ctx, "input", old.InputID, &input); err != nil || !reflect.DeepEqual(old, input) {
					t.Fatal("resume rewrote unknown", input, err)
				}
			}
		})
	}
}

func TestNetworkResumeRestoresLatestManualGenerationAfterExactOwnerRelease(t *testing.T) {
	o, run, hold, session := borrowedNetwork(t)
	ctx := context.Background()
	releaseBorrower(t, o, hold)
	review, err := o.Net.SaveRules(ctx, "w", []netplane.Rule{{ID: "manual-edited", Action: "mock", Status: 200, Body: "latest-manual"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Net.ApplyRevision(ctx, "w", review.Revision, []string{session.SessionID}, map[string]string{session.SessionID: session.Generation}); err != nil {
		t.Fatal(err)
	}
	var updated contracts.NetworkSession
	if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &updated); err != nil {
		t.Fatal(err)
	}
	run.SealedAt = store.Now()
	if err = o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if _, err = o.restoreOwnedNetwork(ctx, "w", session); err != store.ErrConflict {
		t.Fatal("stale generation restored", err)
	}
	if _, err = o.restoreOwnedNetwork(ctx, "other", updated); err == nil {
		t.Fatal("foreign workspace restored")
	}
	restored, err := o.restoreOwnedNetwork(ctx, "w", updated)
	if err != nil || restored.State != "active" || restored.Owner.Kind != "manual" || restored.Owner.RunID != "" || restored.Generation != updated.Generation || restored.BindingID == session.BindingID {
		t.Fatal("manual session not restored", restored, err)
	}
	proxy, _ := url.Parse("http://" + restored.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Get("http://upstream.invalid/check")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "latest-manual" {
		t.Fatal("restored binding lost manual edits", string(body), err)
	}
}

func TestAutomaticNetworkRestoreUsesTheSameOwnerClosureQueryBeforeSeal(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(map[bool]string{false: "closed", true: "unknown"}[uncertain], func(t *testing.T) {
			o, run, hold, session := borrowedNetwork(t)
			ctx := context.Background()
			releaseBorrower(t, o, hold)
			if uncertain {
				input := contracts.NativeInput{InputID: "uncovered", DeviceID: hold.DeviceID, OwnerID: run.RunID, Settlement: "interrupted", ReleaseProofRef: "not-proof"}
				if err := o.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
					t.Fatal(err)
				}
			}
			resources := o.closeRunDevices(ctx, run, map[string]contracts.Hold{hold.DeviceID: hold})
			var current contracts.NetworkSession
			if _, err := o.Store.Get(ctx, "network_session", session.SessionID, &current); err != nil {
				t.Fatal(err)
			}
			if uncertain {
				if current.State != "paused" || current.Owner.Kind != "run" || current.Owner.RunID != run.RunID {
					t.Fatal("automatic restore ignored uncovered unknown", current)
				}
			} else if current.State != "active" || current.Owner.Kind != "manual" || current.Owner.RunID != "" {
				t.Fatal("fully retired borrower blocked before seal", current)
			}
			for _, closure := range resources {
				if closure.Kind == "manual_network_restore" && ((closure.Status == "closed") == uncertain) {
					t.Fatal("automatic restore recorded the wrong closure", closure)
				}
			}
		})
	}
}
