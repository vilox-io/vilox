package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

// This adapter describes an isolated direct-route fixture. Netplane still owns
// the actual local listener, CA, route claim, binding and SQLite transactions.
// Neither this adapter nor the component below talks to a simulator or device.
type iosPreparationAPIRoute struct{}

func (iosPreparationAPIRoute) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return proxyroute.DirectPlan(), nil
}
func (iosPreparationAPIRoute) OpenProxyRoute(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("api-fixture-descriptor-ready", r), nil
}
func (iosPreparationAPIRoute) CloseProxyRoute(_ context.Context, r proxyroute.Route, _ contracts.Device, _ func() error) (string, error) {
	return proxyroute.Proof("api-fixture-descriptor-closed", r), nil
}
func (iosPreparationAPIRoute) ConfirmProxyRouteAbsent(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("api-fixture-descriptor-closed", r), nil
}
func (iosPreparationAPIRoute) VerifyProxyRoute(context.Context, proxyroute.Route) error { return nil }

type iosPreparationAPIFixture struct {
	s       *Server
	token   string
	session netplane.Session
	device  contracts.Device
	ops     string
}

func iosPreparationAPISnapshot() iospreparation.Snapshot {
	proxies := json.RawMessage(`{"HTTPEnable":0,"HTTPProxy":"127.0.0.1","HTTPPort":7897,"HTTPSEnable":0,"HTTPSProxy":"127.0.0.1","HTTPSPort":7897,"ExceptionsList":["localhost"]}`)
	return iospreparation.Snapshot{HostID: "api-fixture-host", UID: 503, SetID: "api-fixture-network-set", PrimaryRoutes: []iospreparation.PrimaryRoute{{Family: "IPv4", ServiceID: "api-primary-service", Interface: "fixture0"}}, PrimaryServices: []string{"api-primary-service"}, Services: []iospreparation.Service{{ID: "api-primary-service", Name: "Fixture Wi-Fi", Interface: "fixture0", Enabled: true, ProxiesEnabled: true, Proxies: proxies, AppliedProxies: proxies}}, EffectiveProxies: json.RawMessage(`{"HTTPEnable":0,"__SCOPED__":{"fixture0":{"HTTPEnable":0}}}`)}
}

func iosPreparationAPISetup(t *testing.T) iosPreparationAPIFixture {
	t.Helper()
	s, token := testAPI(t)
	ctx := t.Context()
	workspace := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"ios": "dev.fixture.ordinary"}, Policy: map[string]any{"mcp": map[string]any{"view": true, "network": true}, "program": map[string]any{"network": true}}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	s.Net.Routes = proxyroute.New(s.Store, map[string]proxyroute.Adapter{"ios": iosPreparationAPIRoute{}}, "api-ios-engine", s.Net.ClaimProxyRoute, s.Net.VerifyProxyListener)
	t.Cleanup(func() {
		if err := s.Net.Close(); err != nil {
			t.Error(err)
		}
	})
	device := contracts.Device{DeviceID: "api-ios-device", Platform: "ios", Kind: "simulator", PlatformIdentityRef: "ios:simulator:api-fixture", DebugTarget: "api-fixture-udid", BootIdentity: "api-fixture-boot", ConnectionGeneration: "api-fixture-connection", Presence: contracts.DevicePresence{Status: "present"}}
	if err := s.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	session, err := s.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: device.DeviceID, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Net.PrepareProxyRoute(ctx, "w", session.SessionID, device, contracts.ProxyRouteRequest{Kind: "direct"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.GetInWorkspace(ctx, "network_session", session.SessionID, "w", &session); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	snapshotPath, component, operations := filepath.Join(directory, "snapshot.json"), filepath.Join(directory, "component"), filepath.Join(directory, "operations")
	raw, err := json.Marshal(iosPreparationAPISnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(snapshotPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
	// A real subprocess implements the deployed component protocol using only
	// temporary files. A swap would leave an explicit marker and be rejected.
	// AuthorizeWriter remains nil, so no test can dispatch even that fixture swap.
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> " + quote(operations) + "\ncase \"$1\" in\nread) exec cat " + quote(snapshotPath) + ";;\nswap) printf '%s' '{\"outcome\":\"rejected\",\"code\":\"FIXTURE_SWAP_MUST_NOT_RUN\"}';;\n*) exit 79;;\nesac\n"
	if err = os.WriteFile(component, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(script))
	if err = s.Net.ConfigureIOSPreparation(netplane.IOSPreparationConfig{EngineInstance: "api-ios-engine", ComponentPath: component, ComponentSHA256: hex.EncodeToString(hash[:]), SharedLeaseDirectory: filepath.Join(t.TempDir(), "shared-host-lease")}); err != nil {
		t.Fatal(err)
	}
	return iosPreparationAPIFixture{s: s, token: token, session: session, device: device, ops: operations}
}

func iosPreparationAPICall(t *testing.T, f iosPreparationAPIFixture, method string, params map[string]any, target any) {
	t.Helper()
	body, err := json.Marshal(contracts.APIRequest{Method: method, WorkspaceID: "w", RequestID: client.RequestID(), Params: params})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	f.s.rpc(w, r)
	// Preserve raw property-list dictionaries through the HTTP boundary. The
	// generic request helper decodes Result into maps and reorders nested JSON,
	// which would change the opaque plan's authoritative bytes before this test.
	var response struct {
		Result json.RawMessage    `json:"result"`
		Error  contracts.APIError `json:"error"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || response.Error.Code != "" {
		t.Fatalf("%s: HTTP %d: %+v", method, w.Code, response.Error)
	}
	if target != nil {
		shape := "IOSProxyPreparation"
		if method == "network.iosPreparation.materials" {
			shape = "IOSProxyMaterials"
		}
		if err = contracts.Validate(shape, response.Result); err != nil {
			t.Fatalf("%s returned noncanonical result: %v", method, err)
		}
		if err = json.Unmarshal(response.Result, target); err != nil {
			t.Fatal(err)
		}
	}
}
func iosPreparationAPIPlan(t *testing.T, f iosPreparationAPIFixture) iospreparation.Record {
	t.Helper()
	var result iospreparation.Record
	iosPreparationAPICall(t, f, "network.iosPreparation.plan", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service"}}, &result)
	return result
}
func iosPreparationAPIApply(r iospreparation.Record) map[string]any {
	return map[string]any{"planId": r.Plan.ID, "planHash": r.Plan.Hash, "bindingHash": r.Plan.BindingHash, "sharedHostApproved": true, "serviceIds": []string{"api-primary-service"}}
}
func iosPreparationAPIError(t *testing.T, f iosPreparationAPIFixture, token, method, workspace, code string, httpStatus int, params map[string]any) {
	t.Helper()
	status, response := request(t, f.s, token, method, workspace, client.RequestID(), params)
	if status != httpStatus || response.Error.Code != code {
		t.Fatalf("%s: want HTTP %d %s, got HTTP %d %+v", method, httpStatus, code, status, response.Error)
	}
}
func iosPreparationAPINoWrite(t *testing.T, f iosPreparationAPIFixture) {
	t.Helper()
	body, err := os.ReadFile(f.ops)
	if err != nil {
		t.Fatal(err)
	}
	ops := strings.Fields(string(body))
	if len(ops) == 0 {
		t.Fatal("fixture never invoked actual component reader")
	}
	for _, op := range ops {
		if op != "read" {
			t.Fatal("unexpected component operation", string(body))
		}
	}
	t.Logf("actual component subprocess reads=%d; swap dispatches=0", len(ops))
}

func TestIOSPreparationRPCPinsExactSessionAppPrimaryServiceAndPublicMaterials(t *testing.T) {
	f := iosPreparationAPISetup(t)
	r := iosPreparationAPIPlan(t, f)
	b := r.Plan.Binding
	if r.State != "planned" || r.Plan.Scope != "shared-mac-host" || b.EngineInstance != "api-ios-engine" || b.WorkspaceID != "w" || b.SessionID != f.session.SessionID || b.DeviceID != f.device.DeviceID || b.NetworkBindingID != f.session.BindingID || b.RouteID != f.session.RouteID || b.ListenerID == "" || b.HostAddress != f.session.Address || b.ProxyAddress != f.session.Address || b.AppID != "dev.fixture.ordinary" || b.DebugTarget != f.device.DebugTarget || b.BootIdentity != f.device.BootIdentity || b.ConnectionGeneration != f.device.ConnectionGeneration || b.PlatformIdentity != f.device.PlatformIdentityRef || r.Plan.BindingHash != iospreparation.BindingHash(b) || r.Plan.Hash != iospreparation.PlanHash(r.Plan) {
		t.Fatal("RPC did not return the exact live owner binding/hashes", b, f.session.RouteID, r.Plan.Hash, iospreparation.PlanHash(r.Plan))
	}
	if !reflect.DeepEqual(r.Plan.Original.PrimaryServices, []string{"api-primary-service"}) || len(r.Plan.Changes) != 1 || r.Plan.Changes[0].ServiceID != "api-primary-service" {
		t.Fatal("plan silently selected another network service", r.Plan)
	}
	var got, verified, closed iospreparation.Record
	params := map[string]any{"planId": r.Plan.ID}
	iosPreparationAPICall(t, f, "network.iosPreparation.get", params, &got)
	if !reflect.DeepEqual(got, r) {
		t.Fatal("get changed the original plan", got, r)
	}
	var materials iospreparation.Materials
	iosPreparationAPICall(t, f, "network.iosPreparation.materials", params, &materials)
	cert, err := x509.ParseCertificate(materials.CADER)
	if err != nil || !cert.IsCA || !bytes.Equal(materials.CADER, r.Plan.CADER) || materials.SHA256["ca.cer"] != b.CASHA256 || len(materials.Profile) == 0 || !strings.Contains(materials.GuideHTML, r.Plan.ID) || !strings.Contains(materials.GuideHTML, b.AppID) || !strings.Contains(materials.GuideHTML, b.SessionID) || materials.Installed || materials.TrustVerified || materials.ProfileSigned {
		t.Fatal("public materials fabricated installation or lost exact plan identity", err, materials.SHA256)
	}
	iosPreparationAPICall(t, f, "network.iosPreparation.verify", params, &verified)
	if verified.Plan.Hash != r.Plan.Hash || verified.State != "planned" || verified.ProxyVerified || verified.TrustVerified || verified.AppTLSVerified {
		t.Fatal("fixture preparation became App/TLS acceptance", verified)
	}
	iosPreparationAPIError(t, f, f.token, "network.iosPreparation.apply", "w", "IOS_MAC_PROXY_WRITER_NOT_DEPLOYED", 200, iosPreparationAPIApply(r))
	iosPreparationAPICall(t, f, "network.iosPreparation.close", params, &closed)
	if closed.State != "closed" || closed.Plan.Hash != r.Plan.Hash || closed.Plan.Binding != b || closed.ProxyVerified || closed.TrustVerified || closed.AppTLSVerified {
		t.Fatal("closing an unapplied plan changed its facts", closed)
	}
	iosPreparationAPINoWrite(t, f)
}

func TestIOSPreparationRPCRejectsForeignScopeAppServiceAndBindingInjection(t *testing.T) {
	f := iosPreparationAPISetup(t)
	if err := f.s.Store.Put(t.Context(), "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other", Apps: map[string]string{"ios": "dev.fixture.ordinary"}}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, workspace, code string
		params                map[string]any
	}{
		{"session", "w", "NOT_FOUND", map[string]any{"sessionId": "foreign-session", "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service"}}},
		{"workspace", "other", "NOT_FOUND", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service"}}},
		{"app", "w", "IOS_PREPARATION_APP_SCOPE_REQUIRED", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.foreign.app", "serviceIds": []string{"api-primary-service"}}},
		{"display-name", "w", "IOS_PREPARATION_INVALID", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"Fixture Wi-Fi"}}},
		{"missing-primary", "w", "IOS_PREPARATION_INVALID", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{}}},
		{"extra-service", "w", "IOS_PREPARATION_INVALID", map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service", "foreign-service"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			iosPreparationAPIError(t, f, f.token, "network.iosPreparation.plan", test.workspace, test.code, 200, test.params)
		})
	}
	for _, field := range []string{"deviceId", "listenerId", "routeId", "bindingHash", "caDer"} {
		t.Run("injected-"+field, func(t *testing.T) {
			params := map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service"}, field: "caller-injected"}
			iosPreparationAPIError(t, f, f.token, "network.iosPreparation.plan", "w", "INVALID_METHOD_PARAMETERS", 400, params)
		})
	}
	r := iosPreparationAPIPlan(t, f)
	for _, method := range []string{"get", "materials", "verify", "close"} {
		iosPreparationAPIError(t, f, f.token, "network.iosPreparation."+method, "other", "NOT_FOUND", 200, map[string]any{"planId": r.Plan.ID})
		iosPreparationAPIError(t, f, f.token, "network.iosPreparation."+method, "w", "NOT_FOUND", 200, map[string]any{"planId": "foreign-plan"})
	}
	iosPreparationAPINoWrite(t, f)
}

func TestIOSPreparationRPCApplyRequiresBothExactHashesEvenAfterReadOnlyClose(t *testing.T) {
	f := iosPreparationAPISetup(t)
	r := iosPreparationAPIPlan(t, f)
	for _, field := range []string{"planHash", "bindingHash"} {
		params := iosPreparationAPIApply(r)
		delete(params, field)
		iosPreparationAPIError(t, f, f.token, "network.iosPreparation.apply", "w", "INVALID_METHOD_PARAMETERS", 400, params)
	}
	// Planned shared-host apply is blocked first by nil deployment authority.
	// Close the never-applied plan through its real RPC, then prove that repeat
	// apply still checks hashes before treating the closed state as a query.
	iosPreparationAPICall(t, f, "network.iosPreparation.close", map[string]any{"planId": r.Plan.ID}, nil)
	for _, field := range []string{"planHash", "bindingHash"} {
		params := iosPreparationAPIApply(r)
		params[field] = strings.Repeat("0", 64)
		iosPreparationAPIError(t, f, f.token, "network.iosPreparation.apply", "w", "IOS_PREPARATION_EXACT_AUTHORIZATION_REQUIRED", 200, params)
	}
	for _, change := range []func(map[string]any){
		func(p map[string]any) { p["sharedHostApproved"] = false },
		func(p map[string]any) { p["serviceIds"] = []string{"Fixture Wi-Fi"} },
	} {
		params := iosPreparationAPIApply(r)
		change(params)
		iosPreparationAPIError(t, f, f.token, "network.iosPreparation.apply", "w", "IOS_PREPARATION_EXACT_AUTHORIZATION_REQUIRED", 200, params)
	}
	iosPreparationAPINoWrite(t, f)
}

func TestIOSPreparationRPCPublicAIHasNoApplyCatalogEntryAndCannotSelfGrantHuman(t *testing.T) {
	f := iosPreparationAPISetup(t)
	r := iosPreparationAPIPlan(t, f)
	method := contracts.Methods["network.iosPreparation.apply"]
	if !method.Human || method.MCP != "" || method.MCPPolicy != "" {
		t.Fatal("shared-host apply is exposed as an AI command", method)
	}
	bootstrap, err := f.s.Auth.Client(t.Context(), "ios-mcp-root", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := f.s.Auth.Authenticate(t.Context(), "Bearer "+bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	delegation, err := f.s.Auth.DelegateMCP(t.Context(), parent, "w")
	if err != nil {
		t.Fatal(err)
	}
	mcp := delegation["token"].(string)
	// The same delegated token may read the plan, but approval booleans and
	// correct hashes do not add the absent MCP operation or human authority.
	status, got := request(t, f.s, mcp, "network.iosPreparation.get", "w", client.RequestID(), map[string]any{"planId": r.Plan.ID})
	if status != 200 || got.Error.Code != "" {
		t.Fatal(status, got.Error)
	}
	iosPreparationAPIError(t, f, mcp, "network.iosPreparation.apply", "w", "MCP_ACTION_POLICY_DENIED", 403, iosPreparationAPIApply(r))
	operator, err := f.s.Auth.Operator(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	program, err := f.s.Auth.DelegateProgram(t.Context(), operator, "w", []string{"network"})
	if err != nil {
		t.Fatal(err)
	}
	iosPreparationAPIError(t, f, program["token"].(string), "network.iosPreparation.apply", "w", "HUMAN_REQUIRED", 403, iosPreparationAPIApply(r))
	for _, field := range []string{"human", "authorizeWriter", "operator"} {
		params := iosPreparationAPIApply(r)
		params[field] = true
		iosPreparationAPIError(t, f, mcp, "network.iosPreparation.apply", "w", "INVALID_METHOD_PARAMETERS", 400, params)
	}
	iosPreparationAPIError(t, f, "invalid-credential", "network.iosPreparation.apply", "w", "UNAUTHENTICATED", 401, iosPreparationAPIApply(r))
	iosPreparationAPINoWrite(t, f)
}

func TestIOSPreparationRPCRejectsChangedLiveRouteBindingBeforePlanning(t *testing.T) {
	f := iosPreparationAPISetup(t)
	device := f.device
	device.ConnectionGeneration = "different-native-connection"
	if err := f.s.Store.Put(t.Context(), "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	iosPreparationAPIError(t, f, f.token, "network.iosPreparation.plan", "w", "IOS_PREPARATION_EXACT_MANUAL_ROUTE_REQUIRED", 200, map[string]any{"sessionId": f.session.SessionID, "appId": "dev.fixture.ordinary", "serviceIds": []string{"api-primary-service"}})
	if _, err := os.Stat(f.ops); !os.IsNotExist(err) {
		t.Fatalf("foreign live binding reached component reader: %v", err)
	}
}
