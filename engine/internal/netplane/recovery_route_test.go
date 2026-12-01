package netplane

import (
	"context"
	"errors"
	"sync"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

type recoveryRouteAdapter struct {
	mu      sync.Mutex
	closes  int
	devices []contracts.Device
	err     error
}

func (a *recoveryRouteAdapter) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return nil, errors.New("unexpected plan")
}

func (a *recoveryRouteAdapter) OpenProxyRoute(context.Context, proxyroute.Route) (string, error) {
	return "", errors.New("unexpected open")
}

func (a *recoveryRouteAdapter) CloseProxyRoute(_ context.Context, _ proxyroute.Route, device contracts.Device, _ func() error) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closes++
	a.devices = append(a.devices, device)
	if a.err != nil {
		return "", a.err
	}
	return "adb-reverse-absent", nil
}

func (a *recoveryRouteAdapter) ConfirmProxyRouteAbsent(context.Context, proxyroute.Route) (string, error) {
	return "", errors.New("unexpected confirm")
}

func (a *recoveryRouteAdapter) VerifyProxyRoute(context.Context, proxyroute.Route) error {
	return nil
}

func (a *recoveryRouteAdapter) removed() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closes
}

func seedRecoveryRoute(t *testing.T, db *store.Store, bootIdentity, state, proof string) proxyroute.Route {
	t.Helper()
	ctx := context.Background()
	const workspace, sessionID, deviceID = "workspace_test", "session_test", "device_test"
	session := contracts.NetworkSession{
		SessionID: sessionID, WorkspaceID: workspace, DeviceID: deviceID, State: "active",
		Generation: "1", RouteID: "route_previous", Address: "127.0.0.1:50000",
		Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
	}
	if err := db.Put(ctx, "network_session", sessionID, workspace, session); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{
		DeviceID: deviceID, Platform: "android", Kind: "simulator", PlatformIdentityRef: "android:emulator-5554",
		DebugTarget: "emulator-5554", BootIdentity: bootIdentity,
		Presence: contracts.DevicePresence{Status: "present", CheckedAt: "2026-12-01T00:00:00Z", Basis: "test", Carriers: []contracts.DeviceCarrier{}},
	}
	if err := db.Put(ctx, "device", deviceID, "", device); err != nil {
		t.Fatal(err)
	}
	route := proxyroute.Route{
		RouteID: "route_previous", WorkspaceID: workspace, SessionID: sessionID, DeviceID: deviceID,
		PlatformIdentityRef: device.PlatformIdentityRef, DebugTarget: device.DebugTarget, ResourceID: "resource_previous",
		StudioInstance: "studio_test", Platform: "android", RuntimeKind: "simulator", BootIdentity: "old-boot",
		ConnectionGeneration: "old-generation", Kind: "reverse", State: state,
		HostAddress: "127.0.0.1:50000", ProxyAddress: "127.0.0.1:49152",
		Metadata: map[string]string{}, ProofRef: proof,
		CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-01T00:00:00Z",
	}
	if err := db.Put(ctx, "proxy_route", route.RouteID, workspace, route); err != nil {
		t.Fatal(err)
	}
	resource := contracts.ResourceClosure{
		ResourceID: route.ResourceID, Kind: "proxy_route", OwnerScope: "manual", OwnerID: sessionID,
		DeviceID: deviceID, Critical: true, Status: "pending",
		Metadata: map[string]any{"routeId": route.RouteID, "sessionId": sessionID, "direction": route.Kind},
	}
	if err := db.Put(ctx, "closure", resource.ResourceID, workspace, resource); err != nil {
		t.Fatal(err)
	}
	return route
}

func recoveredRoute(t *testing.T, db *store.Store, workspace, id string) proxyroute.Route {
	t.Helper()
	var route proxyroute.Route
	if _, err := db.GetInWorkspace(context.Background(), "proxy_route", id, workspace, &route); err != nil {
		t.Fatal(err)
	}
	return route
}

func TestRecoverRemovesReverseRouteDespiteChangedDeviceIdentity(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	adapter := &recoveryRouteAdapter{}
	n := New(db, nil)
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": adapter}, "studio_test", nil, nil)
	route := seedRecoveryRoute(t, db, "new-boot", "ready", "adb-reverse-ready")

	if err := n.Recover(ctx); err != nil {
		t.Fatalf("recovery failed on leftover route: %v", err)
	}
	stored := recoveredRoute(t, db, route.WorkspaceID, route.RouteID)
	if stored.State != "closed" || stored.ErrorCode != "" {
		t.Fatalf("leftover route not closed: %#v", stored)
	}
	if adapter.removed() != 1 {
		t.Fatalf("expected one real removal, got %d", adapter.removed())
	}
}

func TestRecoverRetriesLegacyUnverifiedClosure(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	adapter := &recoveryRouteAdapter{}
	n := New(db, nil)
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": adapter}, "studio_test", nil, nil)
	route := seedRecoveryRoute(t, db, "new-boot", "closed", proxyroute.UnverifiedClosureProof)

	if err := n.Recover(ctx); err != nil {
		t.Fatalf("recovery failed on legacy closure: %v", err)
	}
	stored := recoveredRoute(t, db, route.WorkspaceID, route.RouteID)
	if stored.State != "closed" || stored.ProofRef == proxyroute.UnverifiedClosureProof || stored.ErrorCode != "" {
		t.Fatalf("legacy closure not re-verified: %#v", stored)
	}
	if adapter.removed() != 1 {
		t.Fatalf("expected one real removal, got %d", adapter.removed())
	}
}

func TestRecoverKeepsStartingWhenRouteRemovalFails(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	adapter := &recoveryRouteAdapter{err: errors.New("ADB_REVERSE_REMOVE_FAILED")}
	n := New(db, nil)
	n.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": adapter}, "studio_test", nil, nil)
	route := seedRecoveryRoute(t, db, "new-boot", "unresolved", "PROXY_ROUTE_CLOSE_NOT_DISPATCHED")

	if err := n.Recover(ctx); err != nil {
		t.Fatalf("recovery must continue after a platform removal failure: %v", err)
	}
	stored := recoveredRoute(t, db, route.WorkspaceID, route.RouteID)
	if stored.State == "closed" || stored.ErrorCode != "ADB_REVERSE_REMOVE_FAILED" {
		t.Fatalf("failed removal must stay retryable with its error code: %#v", stored)
	}
	if adapter.removed() == 0 {
		t.Fatal("expected a real removal attempt")
	}
}
