package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"testing"
	"time"
)

type routeProbe struct {
	open, close, inspections int
	opening                  func(Route) (string, error)
	closing                  func(Route) (string, error)
	inspection               func(Route) (string, error)
	verification             func(Route) error
}

func (p *routeProbe) PlanProxyRoute(_ context.Context, _ contracts.Device, _ string, port int64) (map[string]string, error) {
	if port != 0 {
		return map[string]string{"direction": "reverse"}, nil
	}
	return map[string]string{"direction": "direct"}, nil
}
func (p *routeProbe) OpenProxyRoute(_ context.Context, route Route) (string, error) {
	p.open++
	if p.opening != nil {
		return p.opening(route)
	}
	return Proof("route-open", route), nil
}
func (p *routeProbe) CloseProxyRoute(_ context.Context, route Route, _ contracts.Device, beforeDispatch func() error) (string, error) {
	if route.Kind == "reverse" {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	p.close++
	if p.closing != nil {
		return p.closing(route)
	}
	return Proof("route-absent", route), nil
}
func (p *routeProbe) ConfirmProxyRouteAbsent(_ context.Context, route Route) (string, error) {
	p.inspections++
	if p.inspection != nil {
		return p.inspection(route)
	}
	return Proof("route-absent-readonly", route), nil
}
func (p *routeProbe) VerifyProxyRoute(_ context.Context, route Route) error {
	if p.verification != nil {
		return p.verification(route)
	}
	return nil
}

func TestReadyRecordDoesNotHideLostCarrierOrListener(t *testing.T) {
	manager, _, probe, session, device := routeFixture(t)
	route, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	carrierError := errors.New("carrier disconnected")
	probe.verification = func(Route) error { return carrierError }
	if _, err := manager.GetReady(context.Background(), session.WorkspaceID, route.RouteID, device.DeviceID); !errors.Is(err, carrierError) || err.Error() != "PROXY_ROUTE_CARRIER_UNCONFIRMED" || probe.open != 1 {
		t.Fatal("stale ready route was returned or silently re-created", err)
	}
	probe.verification = nil
	listenerError := errors.New("owned listener absent")
	manager.verifyListener = func(context.Context, string, string, string, string) error {
		return listenerError
	}
	if _, err := manager.GetReady(context.Background(), session.WorkspaceID, route.RouteID, device.DeviceID); !errors.Is(err, listenerError) || err.Error() != "PROXY_ROUTE_LISTENER_UNAVAILABLE" || probe.open != 1 {
		t.Fatal("stale listener was treated as live or silently re-created", err)
	}
}

func routeFixture(t *testing.T) (*Manager, *store.Store, *routeProbe, contracts.NetworkSession, contracts.Device) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	session := contracts.NetworkSession{SessionID: "session", WorkspaceID: "workspace", DeviceID: "device", Address: "127.0.0.1:31456", SourceAddress: "127.0.0.1", State: "active", Generation: "1"}
	device := contracts.Device{DeviceID: "device", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4", DebugTarget: "C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4"}
	if err := db.Put(context.Background(), "network_session", session.SessionID, session.WorkspaceID, session); err != nil {
		t.Fatal(err)
	}
	claim := func(ctx context.Context, session contracts.NetworkSession, route Route, resource contracts.ResourceClosure) error {
		var current contracts.NetworkSession
		revision, err := db.GetInWorkspace(ctx, "network_session", session.SessionID, session.WorkspaceID, &current)
		if err != nil || current.State != "active" || current.RouteID != "" || current.DeviceID != route.DeviceID {
			return errors.New("test-claim-session-changed")
		}
		current.RouteID = route.RouteID
		return db.Batch(ctx, []store.Doc{{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Value: current, Expected: &revision}, {Kind: "proxy_route", ID: route.RouteID, Workspace: current.WorkspaceID, Value: route, CreateOnly: true}, {Kind: "closure", ID: resource.ResourceID, Workspace: current.WorkspaceID, Value: resource, CreateOnly: true}}, "route.claimed", route.RouteID, nil)
	}
	probe := &routeProbe{}
	return New(db, map[string]Adapter{"ios": probe}, "studio", claim, func(context.Context, string, string, string, string) error { return nil }), db, probe, session, device
}

func TestClosedLabelCannotReplaceExactClosureProof(t *testing.T) {
	manager, db, probe, session, device := routeFixture(t)
	ctx := context.Background()
	route, err := manager.Prepare(ctx, session, device, Request{Kind: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Close(ctx, session.WorkspaceID, route.RouteID); err != nil {
		t.Fatal(err)
	}
	var resource contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", route.ResourceID, &resource); err != nil {
		t.Fatal(err)
	}
	resource.Status = "pending"
	if err := db.Put(ctx, "closure", resource.ResourceID, session.WorkspaceID, resource); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Close(ctx, session.WorkspaceID, route.RouteID); err == nil || probe.close != 1 {
		t.Fatal("closed route label bypassed missing closing evidence", err, probe.close)
	}
}

func TestPreflightAllowsEphemeralBindWithoutPublishingEndpointOrEffects(t *testing.T) {
	manager, _, probe, session, device := routeFixture(t)
	if err := manager.Preflight(device, "127.0.0.1:0", session.SourceAddress, Request{Kind: "direct"}); err != nil {
		t.Fatal(err)
	}
	if _, err := routeAddress(contracts.NetworkSession{Address: "127.0.0.1:0", SourceAddress: session.SourceAddress}, device, Request{Kind: "direct"}); err == nil {
		t.Fatal("unbound endpoint published")
	}
	for _, request := range []Request{{Kind: "reverse", DevicePort: 18899}, {Kind: "direct", AdvertiseHost: "192.0.2.1"}, {Kind: "direct", DevicePort: 18899}} {
		if err := manager.Preflight(device, "127.0.0.1:0", session.SourceAddress, request); err == nil {
			t.Fatal("invalid topology passed preflight", request)
		}
	}
	if probe.open != 0 || probe.close != 0 {
		t.Fatal("preflight dispatched a route", probe)
	}
}

func TestClaimIsDurableBeforeOpenAndProxyIsReadOnly(t *testing.T) {
	manager, db, probe, session, device := routeFixture(t)
	probe.opening = func(route Route) (string, error) {
		var current contracts.NetworkSession
		var planned Route
		var resource contracts.ResourceClosure
		if _, err := db.Get(context.Background(), "network_session", session.SessionID, &current); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Get(context.Background(), "proxy_route", route.RouteID, &planned); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Get(context.Background(), "closure", route.ResourceID, &resource); err != nil {
			t.Fatal(err)
		}
		if current.RouteID != route.RouteID || planned.State != "planned" || resource.Status != "pending" || resource.OwnerID != session.SessionID {
			t.Fatal("external effect preceded its ownership plan", current, planned, resource)
		}
		return Proof("planned-open", route), nil
	}
	route, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"})
	if err != nil || route.State != "ready" {
		t.Fatal(route, err)
	}
	for range 3 {
		proxy, err := manager.GetReady(context.Background(), session.WorkspaceID, route.RouteID, device.DeviceID)
		if err != nil || proxy.ProxyAddress != session.Address || proxy.State != "ready" {
			t.Fatal(proxy, err)
		}
	}
	if probe.open != 1 || probe.close != 0 {
		t.Fatal("read API created or closed a route", probe)
	}
	if _, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"}); err == nil || probe.open != 1 {
		t.Fatal("stale retry replayed route setup", probe.open, err)
	}
}

func TestUnknownRouteEffectsAndCloseFailuresStayUnresolved(t *testing.T) {
	manager, db, probe, session, device := routeFixture(t)
	probe.opening = func(Route) (string, error) { return "", errors.New("response lost after dispatch") }
	route, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"})
	if err == nil || route.State != "unresolved" || probe.open != 1 {
		t.Fatal(route, probe, err)
	}
	if _, err := manager.GetReady(context.Background(), session.WorkspaceID, route.RouteID, device.DeviceID); err == nil || probe.open != 1 {
		t.Fatal("unresolved route became readable/replayed", err)
	}
	probe.closing = func(Route) (string, error) { return "", errors.New("deletion readback still present") }
	closed, err := manager.Close(context.Background(), session.WorkspaceID, route.RouteID)
	var resource contracts.ResourceClosure
	_, readErr := db.Get(context.Background(), "closure", route.ResourceID, &resource)
	if err == nil || readErr != nil || closed.State != "unresolved" || resource.Status != "unresolved" {
		t.Fatal(closed, resource, err, readErr)
	}
}

func TestSessionClosedDuringPreparationCannotPublishReady(t *testing.T) {
	manager, db, probe, session, device := routeFixture(t)
	probe.opening = func(route Route) (string, error) {
		var current contracts.NetworkSession
		_, _ = db.Get(context.Background(), "network_session", session.SessionID, &current)
		current.State = "closed"
		if err := db.Put(context.Background(), "network_session", session.SessionID, session.WorkspaceID, current); err != nil {
			t.Fatal(err)
		}
		return Proof("late-open", route), nil
	}
	route, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"})
	if err == nil || route.State != "unresolved" {
		t.Fatal("closed session published a usable route", route, err)
	}
	stored, _ := manager.Get(context.Background(), session.WorkspaceID, route.RouteID)
	if stored.State != "unresolved" {
		t.Fatal(stored)
	}
}

func TestWildcardNeedsExplicitLocalAdvertiseAndIOSRuntimeAddressScope(t *testing.T) {
	_, _, _, session, device := routeFixture(t)
	session.Address = "0.0.0.0:45678"
	if _, err := routeAddress(session, device, Request{Kind: "direct"}); err == nil {
		t.Fatal("wildcard became a phone endpoint")
	}
	proxy, err := routeAddress(session, device, Request{Kind: "direct", AdvertiseHost: "127.0.0.1"})
	if err != nil || proxy != "127.0.0.1:45678" {
		t.Fatal("actual bound port or explicit host lost", proxy, err)
	}
	if _, err := routeAddress(session, device, Request{Kind: "direct", AdvertiseHost: "192.0.2.1"}); err == nil {
		t.Fatal("unowned interface was advertised")
	}
	device.Kind = "physical"
	if _, err := routeAddress(session, device, Request{Kind: "direct", AdvertiseHost: "127.0.0.1"}); err == nil {
		t.Fatal("physical iPhone loopback borrowed Simulator reachability")
	}
}

func TestRouteReadinessRequiresTheExactDevice(t *testing.T) {
	manager, _, probe, session, device := routeFixture(t)
	route, err := manager.Prepare(context.Background(), session, device, Request{Kind: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.GetReady(context.Background(), session.WorkspaceID, route.RouteID, "other-device"); err == nil {
		t.Fatal("other device obtained this proxy")
	}
	if probe.open != 1 || probe.close != 0 {
		t.Fatal(probe)
	}
}

func priorReverseFixture(t *testing.T) (*Manager, *store.Store, *routeProbe, Route) {
	t.Helper()
	m, db, probe, session, device := routeFixture(t)
	device.Platform, device.Kind = "android", "physical"
	device.PlatformIdentityRef, device.DebugTarget = "android:hardware", "selected"
	m.adapters = map[string]Adapter{"android": probe}
	route, err := m.Prepare(context.Background(), session, device, Request{Kind: "reverse", DevicePort: 18899})
	if err != nil {
		t.Fatal(err)
	}
	return New(db, m.adapters, "later-studio", m.claim, m.verifyListener), db, probe, route
}

func TestPriorStudioCloseUsesOnlyAbsenceInspectionAndKeepsOriginalProof(t *testing.T) {
	m, db, probe, route := priorReverseFixture(t)
	closed, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID)
	if err != nil || closed.State != "closed" || closed.ProofRef == "" || probe.inspections != 1 || probe.close != 0 || probe.open != 1 {
		t.Fatal(closed, err, probe)
	}
	var resource contracts.ResourceClosure
	if _, err := db.Get(context.Background(), "closure", route.ResourceID, &resource); err != nil || resource.Status != "closed" || resource.ProofRef != closed.ProofRef {
		t.Fatal(resource, err)
	}
	// A later mapping at the same endpoint must not be inspected or deleted by
	// a repeat of the already closed historical request.
	probe.inspection = func(Route) (string, error) { t.Fatal("historical close inspected replacement"); return "", nil }
	again, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID)
	if err != nil || again.ProofRef != closed.ProofRef || probe.inspections != 1 || probe.close != 0 {
		t.Fatal(again, err, probe)
	}
}

func TestCurrentStudioReverseCloseRetainsOwnedRemovalPath(t *testing.T) {
	m, _, probe, route := priorReverseFixture(t)
	m.studio = route.StudioInstance
	closed, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID)
	if err != nil || closed.State != "closed" || closed.ProofRef == "" || probe.close != 1 || probe.inspections != 0 || probe.open != 1 {
		t.Fatal("current owner did not use its exact removal path", closed, err, probe)
	}
}

func TestPriorStudioUnconfirmedAbsenceNeverDeletesOrSettles(t *testing.T) {
	for _, missingProof := range []bool{false, true} {
		t.Run(map[bool]string{false: "present or unavailable", true: "missing proof"}[missingProof], func(t *testing.T) {
			m, db, probe, route := priorReverseFixture(t)
			probe.inspection = func(Route) (string, error) {
				if missingProof {
					return "", nil
				}
				return "", errors.New("original mapping remains")
			}
			closed, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID)
			var resource contracts.ResourceClosure
			_, readErr := db.Get(context.Background(), "closure", route.ResourceID, &resource)
			if err == nil || readErr != nil || closed.State != "unresolved" || resource.Status != "unresolved" || probe.inspections != 1 || probe.close != 0 || probe.open != 1 {
				t.Fatal(closed, resource, err, readErr, probe)
			}
		})
	}
}

func TestCloseReceiptCannotOverwriteChangesDuringCarrierIO(t *testing.T) {
	for _, kind := range []string{"proxy_route", "closure"} {
		for _, failedInspection := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/absent", true: "/unconfirmed"}[failedInspection], func(t *testing.T) {
				m, db, probe, route := priorReverseFixture(t)
				entered, release := make(chan struct{}), make(chan struct{})
				probe.inspection = func(Route) (string, error) {
					close(entered)
					<-release
					if failedInspection {
						return "", errors.New("carrier unavailable")
					}
					return "absence-readback", nil
				}
				result := make(chan error, 1)
				go func() { _, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID); result <- err }()
				select {
				case <-entered:
				case err := <-result:
					t.Fatal("close did not enter carrier inspection", err)
				case <-time.After(3 * time.Second):
					t.Fatal("inspection did not start")
				}
				var originalResource contracts.ResourceClosure
				if _, err := db.Get(context.Background(), "closure", route.ResourceID, &originalResource); err != nil {
					close(release)
					t.Fatal(err)
				}
				if kind == "proxy_route" {
					route.StudioInstance = "replacement-owner"
					if err := db.Put(context.Background(), kind, route.RouteID, route.WorkspaceID, route); err != nil {
						close(release)
						t.Fatal(err)
					}
				} else {
					originalResource.OwnerID = "replacement-session"
					if err := db.Put(context.Background(), kind, route.ResourceID, route.WorkspaceID, originalResource); err != nil {
						close(release)
						t.Fatal(err)
					}
				}
				close(release)
				if err := <-result; err == nil {
					t.Fatal("late inspection acquired a replacement revision")
				}
				stored, err := m.Get(context.Background(), route.WorkspaceID, route.RouteID)
				var resource contracts.ResourceClosure
				_, resourceErr := db.Get(context.Background(), "closure", route.ResourceID, &resource)
				if err != nil || resourceErr != nil || stored.State != "ready" || resource.Status != "pending" || stored.StudioInstance != route.StudioInstance || resource.OwnerID != originalResource.OwnerID || resource.ProofRef != originalResource.ProofRef || probe.close != 0 {
					t.Fatal("partial or stale receipt overwrote ownership", stored, resource, err, resourceErr)
				}
			})
		}
	}
}

func TestCloseRejectsResourceOwnerMismatchBeforeCarrierIO(t *testing.T) {
	for _, field := range []string{"resource id", "scope", "owner", "device", "kind"} {
		t.Run(field, func(t *testing.T) {
			m, db, probe, route := priorReverseFixture(t)
			var resource contracts.ResourceClosure
			if _, err := db.Get(context.Background(), "closure", route.ResourceID, &resource); err != nil {
				t.Fatal(err)
			}
			switch field {
			case "resource id":
				resource.ResourceID = "neighbor"
			case "scope":
				resource.OwnerScope = "run"
			case "owner":
				resource.OwnerID = "neighbor"
			case "device":
				resource.DeviceID = "neighbor"
			case "kind":
				resource.Kind = "native_process"
			}
			if err := db.Put(context.Background(), "closure", route.ResourceID, route.WorkspaceID, resource); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Close(context.Background(), route.WorkspaceID, route.RouteID); err == nil || probe.inspections != 0 || probe.close != 0 {
				t.Fatal("mismatched closure reached carrier", err, probe)
			}
		})
	}
}
