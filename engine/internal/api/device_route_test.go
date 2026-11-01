package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	route "dev.vilox/engine/internal/devicehostroute"
)

type hostRouteProbe struct{ opens, closes atomic.Int32 }

func (*hostRouteProbe) PlanHostRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"direction": "direct"}, nil
}
func (p *hostRouteProbe) OpenHostRoute(_ context.Context, r route.Binding) (string, error) {
	p.opens.Add(1)
	return route.Proof("direct-route-declared", r), nil
}
func (p *hostRouteProbe) CloseHostRoute(_ context.Context, r route.Binding) (string, error) {
	p.closes.Add(1)
	return route.Proof("direct-route-descriptor-retired", r), nil
}
func (*hostRouteProbe) ConfirmHostRouteAbsent(_ context.Context, r route.Binding) (string, error) {
	return route.Proof("direct-route-descriptor-retired", r), nil
}
func (*hostRouteProbe) VerifyHostRoute(context.Context, route.Binding) error { return nil }

func TestDeviceRouteRPCRequiresWorkspaceAndDeviceManage(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	managed, err := s.Auth.Client(ctx, "route-manager", "desktop", []string{"view", "device.manage"})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"device.route.create", "device.route.get", "device.route.close", "device.route.list"} {
		params := map[string]any{"routeId": "test-route"}
		if method == "device.route.list" {
			params = map[string]any{}
		}
		if method == "device.route.create" {
			params = map[string]any{"routeId": "test-route", "deviceId": "device", "hostOrigin": "http://127.0.0.1:49321", "kind": "direct"}
		}
		status, response := request(t, s, token, method, "w", client.RequestID(), params)
		if status != 403 || response.Error.Code == "" {
			t.Fatal("missing device.manage admitted", method, status, response)
		}
		status, response = request(t, s, managed, method, "", client.RequestID(), params)
		if status != 400 || response.Error.Code != "WORKSPACE_REQUIRED" {
			t.Fatal(method, status, response)
		}
	}
}

func TestDeviceRouteRealOperatorRPCPersistsAndShutdownClosesOwnedDescriptor(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	probe := &hostRouteProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", BackendOrigins: []string{server.URL}}); err != nil {
		t.Fatal(err)
	}
	d := contracts.Device{DeviceID: "sim", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:exact", DebugTarget: "exact"}
	if err := s.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	s.Authority = authority.New(s.Store, s.Evidence, nil)
	manager, err := route.New(s.Store, map[string]route.Adapter{"ios": probe}, "test-engine")
	if err != nil {
		t.Fatal(err)
	}
	s.HostRoutes = manager
	directory, err := os.MkdirTemp("", "route-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	s.Socket = filepath.Join(directory, "engine.sock")
	s.OperatorSocket = client.OperatorSocket(s.Socket)
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready, finished := make(chan struct{}), make(chan error, 1)
	go func() { finished <- s.Serve(serveCtx, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("operator RPC did not start")
	}
	c := client.New(s.OperatorSocket, "")
	defer c.HTTP.CloseIdleConnections()
	params := map[string]any{"routeId": "actual-owner", "deviceId": d.DeviceID, "hostOrigin": server.URL, "kind": "direct"}
	var created contracts.HostServiceRoute
	raw, err := c.Call(ctx, "device.route.create", "w", params)
	if err != nil || json.Unmarshal(raw, &created) != nil {
		t.Fatal(string(raw), err)
	}
	if err := contracts.Validate("HostServiceRoute", created); err != nil {
		t.Fatal(err)
	}
	if created.State != "ready" || probe.opens.Load() != 1 {
		t.Fatal(created)
	}
	if _, err := c.Call(ctx, "device.route.create", "w", params); err != nil || probe.opens.Load() != 1 {
		t.Fatal("same stable route ID replayed", err)
	}
	if _, err := c.Call(ctx, "device.route.get", "w", map[string]any{"routeId": created.RouteID}); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("route owner prevented HTTP drain")
	}
	closed, err := manager.Get(ctx, "w", created.RouteID)
	if err != nil || closed.State != "closed" || probe.closes.Load() != 1 {
		t.Fatal(closed, err)
	}
}
