package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	route "dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/mcpserver"
	"dev.vilox/engine/internal/store"
)

type cliRouteCarrier struct{ opens, closes atomic.Int32 }

func (*cliRouteCarrier) PlanHostRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"direction": "direct"}, nil
}
func (p *cliRouteCarrier) OpenHostRoute(_ context.Context, b route.Binding) (string, error) {
	p.opens.Add(1)
	return route.Proof("direct-route-declared", b), nil
}
func (p *cliRouteCarrier) CloseHostRoute(_ context.Context, b route.Binding) (string, error) {
	p.closes.Add(1)
	return route.Proof("direct-route-descriptor-retired", b), nil
}
func (*cliRouteCarrier) ConfirmHostRouteAbsent(_ context.Context, b route.Binding) (string, error) {
	return route.Proof("direct-route-descriptor-retired", b), nil
}
func (*cliRouteCarrier) VerifyHostRoute(context.Context, route.Binding) error { return nil }

type cliRouteHost struct {
	server         *api.Server
	carrier        *cliRouteCarrier
	origin         string
	operator, view *client.Client
	bootstrapToken string
}

// Only the direct carrier descriptor is doubled. The local origin probe,
// route/closure persistence, RPC authorization and MCP delegation are real.
func newCLIRouteHost(t *testing.T) *cliRouteHost {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(origin.Close)
	for _, id := range []string{"route-project", "other-project", "view-project"} {
		ws := contracts.Workspace{WorkspaceID: id, Name: id, Root: t.TempDir(), BackendOrigins: []string{origin.URL}, Policy: map[string]any{"mcp": map[string]any{"view": true, "device": id != "view-project"}}}
		if err := db.Put(ctx, "workspace", id, id, ws); err != nil {
			t.Fatal(err)
		}
	}
	device := contracts.Device{DeviceID: "route-simulator", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:route-fixture", DebugTarget: "route-fixture"}
	if err := db.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	carrier := &cliRouteCarrier{}
	manager, err := route.New(db, map[string]route.Adapter{"ios": carrier}, "route-cli-test-engine")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "vilox-route-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	auth := authz.New(db)
	bootstrap, err := auth.Client(ctx, "route-mcp", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	view, err := auth.Client(ctx, "route-view", "cli", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	s := &api.Server{Store: db, Auth: auth, Authority: authority.New(db, ev, nil), Evidence: ev, HostRoutes: manager, Socket: filepath.Join(dir, "rpc"), OperatorSocket: filepath.Join(dir, "operator")}
	ctx, cancel := context.WithCancel(ctx)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- s.Serve(ctx, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("isolated route API did not start")
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	h := &cliRouteHost{server: s, carrier: carrier, origin: origin.URL, operator: client.New(s.OperatorSocket, ""), view: client.New(s.Socket, view), bootstrapToken: bootstrap}
	t.Cleanup(func() { h.operator.HTTP.CloseIdleConnections(); h.view.HTTP.CloseIdleConnections() })
	return h
}

func routeCLIProcess(t *testing.T, args ...string) (int, []byte) {
	t.Helper()
	args = append([]string{"--state", t.TempDir()}, args...)
	raw, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIProductProcessHelper$")
	cmd.Env = append(os.Environ(), "VILOX_PRODUCT_CLI_ARGS="+string(raw), "VILOX_WORKSPACE=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, out
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		t.Fatal(err)
	}
	return exited.ExitCode(), out
}

func TestDeviceRouteCanonicalCatalogAndCLIHelp(t *testing.T) {
	for _, action := range []string{"create", "get", "close", "list"} {
		method := "device.route." + action
		info := contracts.Methods[method]
		if info.CLI != "devices route "+action || info.MCP != "vilox_devices" || info.MCPPolicy != "device" || info.Scope != "device.manage" || info.Workspace != "required" || info.Human {
			t.Fatal(method, info)
		}
		if mcpserver.Action(info.MCP, method) != "route."+action || mcpserver.Resolve("vilox_devices", "route."+action) != method || contracts.DeviceManagementMethod(method) {
			t.Fatal("route lost its project-scoped canonical identity", method)
		}
		code, out := routeCLIProcess(t, "help", "devices", "route", action)
		if code != 0 || !bytes.Contains(out, []byte("vilox devices route "+action)) {
			t.Fatal(method, code, string(out))
		}
	}
	_, params, err := catalogInvocation([]string{"devices", "route", "create", "--route-id", "one", "--device-id", "route-simulator", "--host-origin", "http://127.0.0.1:12345", "--kind", "reverse", "--device-port", "12346"})
	if err != nil || params["routeId"] != "one" || params["deviceId"] != "route-simulator" || params["devicePort"].(json.Number).String() != "12346" {
		t.Fatal(params, err)
	}
	for _, args := range [][]string{
		{"devices", "route", "create", "--params", `{"routeId":"one","deviceId":"sim","hostOrigin":"http://127.0.0.1:12345","kind":"reverse"}`},
		{"devices", "route", "create", "--params", `{"routeId":"one","deviceId":"sim","hostOrigin":"http://127.0.0.1:12345","kind":"direct","devicePort":12346}`},
		{"devices", "route", "get", "--device", "sim"},
		{"devices", "route", "get", "--route-id", "one", "--route-id", "two"},
	} {
		if _, _, err := catalogInvocation(args); err == nil {
			t.Fatal("invalid canonical route flags admitted", args)
		}
	}
	if code, out := routeCLIProcess(t, "devices", "route", "list", "--json"); code != 64 || !bytes.Contains(out, []byte("--workspace is required")) {
		t.Fatal(code, string(out))
	}
}

func TestDeviceRouteCLIParsedCommandsUseRealScopedRPC(t *testing.T) {
	h := newCLIRouteHost(t)
	call := func(action, workspace string, flags ...string) json.RawMessage {
		t.Helper()
		method, params, err := catalogInvocation(append([]string{"devices", "route", action}, flags...))
		if err != nil || method != "device.route."+action {
			t.Fatal(method, params, err)
		}
		raw, err := h.operator.Call(context.Background(), method, workspace, params)
		if err != nil || !json.Valid(raw) || appOperationExit(method, raw) != 0 {
			t.Fatal("canonical route result became an App operation failure", method, string(raw), err)
		}
		return raw
	}
	for _, id := range []string{"cli-one", "cli-two"} {
		raw := call("create", "route-project", "--route-id", id, "--device-id", "route-simulator", "--host-origin", h.origin, "--kind", "direct")
		var created contracts.HostServiceRoute
		if json.Unmarshal(raw, &created) != nil || created.RouteID != id || created.State != "ready" || created.ResourceID == "" || created.ProofRef == "" {
			t.Fatal(string(raw))
		}
		call("get", "route-project", "--route-id", id)
	}
	var listed []contracts.HostServiceRoute
	if raw := call("list", "route-project"); json.Unmarshal(raw, &listed) != nil || len(listed) != 2 {
		t.Fatal(string(raw))
	}
	call("close", "route-project", "--route-id", "cli-one")
	var other contracts.HostServiceRoute
	if raw := call("get", "route-project", "--route-id", "cli-two"); json.Unmarshal(raw, &other) != nil || other.State != "ready" {
		t.Fatal("closing one route affected another", string(raw))
	}
	for _, method := range []string{"device.route.create", "device.route.get", "device.route.list", "device.route.close"} {
		params := map[string]any{"routeId": "cli-two"}
		if method == "device.route.list" {
			params = map[string]any{}
		} else if method == "device.route.create" {
			params = map[string]any{"routeId": "forbidden", "deviceId": "route-simulator", "hostOrigin": h.origin, "kind": "direct"}
		}
		_, err := h.view.Call(context.Background(), method, "route-project", params)
		var denied *client.CallError
		if !errors.As(err, &denied) || denied.HTTPStatus != http.StatusForbidden || cliErrorExit(err) != 77 {
			t.Fatal("missing device.manage scope admitted", method, err)
		}
	}
	for _, action := range []string{"get", "close"} {
		if _, err := h.operator.Call(context.Background(), "device.route."+action, "other-project", map[string]any{"routeId": "cli-two"}); err == nil {
			t.Fatal("foreign route admitted", action)
		}
	}
	if raw := call("list", "other-project"); string(raw) != "[]" {
		t.Fatal("foreign route leaked into list", string(raw))
	}
	call("close", "route-project", "--route-id", "cli-two")
	if h.carrier.opens.Load() != 2 || h.carrier.closes.Load() != 2 {
		t.Fatal(h.carrier.opens.Load(), h.carrier.closes.Load())
	}
}

func routeMCPValue[T any](t *testing.T, reply map[string]any) T {
	t.Helper()
	result, ok := reply["result"].(map[string]any)
	if !ok || reply["error"] != nil || result["isError"] == true {
		t.Fatal("route MCP failed", reply)
	}
	content := result["content"].([]any)[0].(map[string]any)["text"].(string)
	var value T
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		t.Fatal(content, err)
	}
	return value
}

func TestDeviceRouteMCPStdioProjectGrantAndIndependentLifecycle(t *testing.T) {
	h := newCLIRouteHost(t)
	bootstrap := func() (*client.Client, error) { return client.New(h.server.Socket, h.bootstrapToken), nil }
	args := func(params map[string]any) map[string]any { return map[string]any{"params": params} }
	create := func(id string) map[string]any {
		return args(map[string]any{"routeId": id, "deviceId": "route-simulator", "hostOrigin": h.origin, "kind": "direct"})
	}
	script := mcpMessage(1, "initialize", nil) + mcpMessage(2, "tools/list", nil) + mcpTool(3, "workspace.select", map[string]any{"workspaceId": "route-project"}) + mcpMessage(4, "tools/list", nil)
	script += mcpTool(5, "device.route.create", create("mcp-one")) + mcpTool(6, "device.route.create", create("mcp-two")) + mcpTool(7, "device.route.get", args(map[string]any{"routeId": "mcp-one"})) + mcpTool(8, "device.route.list", args(map[string]any{}))
	script += mcpTool(9, "device.route.close", args(map[string]any{"routeId": "mcp-one"})) + mcpTool(10, "device.route.get", args(map[string]any{"routeId": "mcp-two"})) + mcpTool(11, "device.route.get", map[string]any{"workspaceId": "other-project", "params": map[string]any{"routeId": "mcp-two"}}) + mcpTool(12, "device.route.close", args(map[string]any{"routeId": "mcp-two"}))
	replies, _, _ := mcpReplies(t, script, "", bootstrap)
	before, after := toolNames(t, replies[2]), toolNames(t, replies[4])
	for _, action := range []string{"create", "get", "close", "list"} {
		if before["device.route."+action] || !after["device.route."+action] {
			t.Fatal("project device policy was not reflected in tools/list", action, before, after)
		}
	}
	for id, expected := range map[int]string{5: "ready", 6: "ready", 7: "ready", 9: "closed", 10: "ready", 12: "closed"} {
		r := routeMCPValue[contracts.HostServiceRoute](t, replies[id])
		if r.State != expected || r.WorkspaceID != "route-project" || r.ProofRef == "" {
			t.Fatal(id, r)
		}
		if err := contracts.Validate("HostServiceRoute", r); err != nil {
			t.Fatal(err)
		}
		if expected == "closed" {
			var closure contracts.ResourceClosure
			if _, err := h.server.Store.Get(context.Background(), "closure", r.ResourceID, &closure); err != nil || closure.Status != "closed" || closure.ProofRef != r.ProofRef || closure.OwnerID != r.RouteID {
				t.Fatal("MCP close did not retain the exact durable owner proof", r, closure, err)
			}
		}
	}
	if rows := routeMCPValue[[]contracts.HostServiceRoute](t, replies[8]); len(rows) != 2 || rows[0].ResourceID == rows[1].ResourceID {
		t.Fatal(rows)
	}
	if replies[11]["error"] == nil || !hasText(replies[11], "Workspace outside delegated scope") || h.carrier.opens.Load() != 2 || h.carrier.closes.Load() != 2 {
		t.Fatal(replies[11], h.carrier.opens.Load(), h.carrier.closes.Load())
	}
	// Without the project's device grant, discovery and invocation agree. The
	// global device principal is deliberately insufficient for project routes.
	script = mcpMessage(1, "initialize", nil) + mcpTool(2, "workspace.select", map[string]any{"workspaceId": "view-project"}) + mcpMessage(3, "tools/list", nil)
	for i, action := range []string{"create", "get", "close", "list"} {
		params := args(map[string]any{"routeId": "mcp-two"})
		if action == "create" {
			params = create("forbidden")
		} else if action == "list" {
			params = args(map[string]any{})
		}
		script += mcpTool(4+i, "device.route."+action, params)
	}
	replies, _, _ = mcpReplies(t, script, "", bootstrap)
	for i, action := range []string{"create", "get", "close", "list"} {
		if toolNames(t, replies[3])["device.route."+action] || replies[4+i]["error"] == nil || !hasText(replies[4+i], "Tool not permitted") {
			t.Fatal(action, replies)
		}
	}
	if h.carrier.opens.Load() != 2 || h.carrier.closes.Load() != 2 {
		t.Fatal("denied MCP mutated carrier", h.carrier.opens.Load(), h.carrier.closes.Load())
	}
}

func TestDeviceRouteMCPDelegatedScopeHonorsLiveProjectPolicy(t *testing.T) {
	h := newCLIRouteHost(t)
	ctx := context.Background()
	bootstrap := client.New(h.server.Socket, h.bootstrapToken)
	defer bootstrap.HTTP.CloseIdleConnections()
	grant := rpcValue[struct {
		Token  string   `json:"token"`
		Scopes []string `json:"scopes"`
	}](t, bootstrap, "auth.delegateMcp", "route-project", nil)
	if !strings.Contains(strings.Join(grant.Scopes, ","), "device.manage") {
		t.Fatal("project device policy did not grant the canonical required scope", grant.Scopes)
	}
	delegated := bootstrap.Delegated(grant.Token)
	defer delegated.HTTP.CloseIdleConnections()
	defer func() {
		if err := closeMCPClient(ctx, delegated); err != nil {
			t.Error(err)
		}
	}()
	if rows := rpcValue[[]contracts.HostServiceRoute](t, delegated, "device.route.list", "route-project", nil); len(rows) != 0 {
		t.Fatal(rows)
	}
	var workspace contracts.Workspace
	if _, err := h.server.Store.Get(ctx, "workspace", "route-project", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.Policy["mcp"].(map[string]any)["device"] = false
	if err := h.server.Store.Put(ctx, "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"create", "get", "list", "close"} {
		params := map[string]any{"routeId": "revoked-route"}
		if action == "create" {
			params = map[string]any{"routeId": "revoked-route", "deviceId": "route-simulator", "hostOrigin": h.origin, "kind": "direct"}
		} else if action == "list" {
			params = map[string]any{}
		}
		_, err := delegated.Call(ctx, "device.route."+action, "route-project", params)
		var denied *client.CallError
		if !errors.As(err, &denied) || denied.HTTPStatus != http.StatusForbidden || denied.APIError.Code != "MCP_ACTION_POLICY_DENIED" {
			t.Fatal("an already delegated token bypassed the current project policy", action, err)
		}
	}
	if h.carrier.opens.Load() != 0 || h.carrier.closes.Load() != 0 {
		t.Fatal("revoked policy dispatched a carrier operation")
	}
}

func TestMCPAppOperationResultClassificationRemainsMethodSpecific(t *testing.T) {
	for _, tc := range []struct {
		method, result string
		failed         bool
	}{
		{"device.app.launch", `{"operationId":"app-op","state":"settled_ok"}`, false},
		{"device.app.launch", `{"operationId":"app-op","state":"settled_error"}`, true},
		{"device.app.launch", `{"operationId":"app-op","state":"unknown"}`, true},
		{"device.app.recovery.plan", `{"planId":"plan","operationId":"app-op","status":"recoverable"}`, false},
		{"device.app.list", `{"apps":[]}`, false},
		{"device.app.sdk.connect", `{"sessionId":"sdk-session","state":"ready"}`, false},
		{"device.app.sdk.call", `{"callId":"sdk-call","state":"settled_ok","result":{}}`, false},
		{"device.app.sdk.close", `{"closed":true}`, false},
	} {
		t.Run(tc.method+tc.result, func(t *testing.T) {
			c := client.New("unused", "test")
			c.HTTP = &http.Client{Transport: mcpRoundTripper(func(r *http.Request) (*http.Response, error) {
				var request contracts.APIRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Method != tc.method {
					t.Fatal(request, err)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"result":` + tc.result + `}`))}, nil
			})}
			s := mcpConnection{client: c, workspace: "w", scopes: []string{"view", "device.manage", "control.manual"}, policy: map[string]any{"view": true, "device": true}}
			result, rpcErr, _ := s.handle(context.Background(), mcpRequest{Method: "tools/call", Params: semanticTool(tc.method, map[string]any{"params": map[string]any{"deviceId": "device", "appId": "example.app"}})}, func() {})
			if rpcErr != nil || (result.(map[string]any)["isError"] == true) != tc.failed {
				t.Fatal(tc, result, rpcErr)
			}
			if !returnsAppOperation(tc.method) && appOperationExit(tc.method, []byte(tc.result)) != 0 {
				t.Fatal("a non-AppOperation response changed the CLI exit code", tc)
			}
		})
	}
}

func TestAppOperationResultClassificationMatchesCanonicalContract(t *testing.T) {
	raw, err := os.ReadFile("../../internal/contracts/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Methods map[string]struct {
			Result struct {
				Ref string `json:"$ref"`
			} `json:"result"`
		} `json:"x-methods"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	for method, info := range document.Methods {
		if returnsAppOperation(method) != (info.Result.Ref == "#/$defs/AppOperation") {
			t.Fatal("method result classifier differs from the canonical result DTO", method, info.Result.Ref)
		}
	}
}

func TestDeviceRouteMCPRequiresExplicitWorkspaceWithoutHostIO(t *testing.T) {
	called := 0
	script := mcpMessage(1, "initialize", nil) + mcpTool(2, "device.route.list", map[string]any{"params": map[string]any{}})
	replies, _, _ := mcpReplies(t, script, "", func() (*client.Client, error) {
		called++
		return nil, errors.New("must not bootstrap without selection")
	})
	if called != 0 || !hasText(replies[2], "MCP_WORKSPACE_REQUIRED") {
		t.Fatal(called, replies)
	}
	for _, name := range []string{"device_route_create", "device.route.create", "devices_route_create"} {
		if mcpserver.Resolve(name, "create") != "" {
			t.Fatal("legacy route tool alias exposed", name)
		}
	}
	var help bytes.Buffer
	if catalogHelp(&help, []string{"devices", "route"}) != 0 || strings.Count(help.String(), "vilox devices route ") != 4 {
		t.Fatal(help.String())
	}
}
