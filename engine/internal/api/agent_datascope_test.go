package api

import (
	"context"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func newDataScopeResolverServer(t *testing.T) (*Server, contracts.Device) {
	t.Helper()
	server := newDataScopeServer(t)
	device := contracts.Device{
		DeviceID:            "device_datascope",
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-datascope",
	}
	server.Authority = prepareInputFactsAuthority(t, &inputFactsProvider{device: device})
	return server, device
}

func declareDataScope(t *testing.T, server *Server, workspaceID string, appIDs ...string) {
	t.Helper()
	w, err := server.workspace(context.Background(), workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := callSetDataScope(server, authz.Operator(), workspaceID, map[string]any{"applications": reviewedScopes(w, appIDs...)}); err != nil {
		t.Fatalf("workspace.setDataScope: %v", err)
	}
}

func nativeScopeRequest(device contracts.Device, workspaceID string) agentloop.ScopeRequest {
	return agentloop.ScopeRequest{
		WorkspaceID:       workspaceID,
		DeviceID:          device.DeviceID,
		AppID:             "reader",
		Package:           "com.example.reader",
		ForegroundPackage: "com.example.reader",
		Method:            "device.act",
		Primitive:         "tap",
	}
}

func resolveDataScope(t *testing.T, server *Server, req agentloop.ScopeRequest) agentloop.ScopeResolution {
	t.Helper()
	resolution, err := server.resolveAgentDataScope(context.Background(), req)
	if err != nil {
		t.Fatalf("resolveAgentDataScope: %v", err)
	}
	return resolution
}

func TestAgentDataScopeNativeDeclaredDirect(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	resolution := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID))
	if resolution.Scope != agentloop.ScopeResettableTest {
		t.Fatalf("native in-scope scope = %q reason %q, want resettableTest", resolution.Scope, resolution.Reason)
	}
	if !strings.HasPrefix(resolution.Fingerprint, "sha256:") {
		t.Fatalf("fingerprint shape = %q", resolution.Fingerprint)
	}
	again := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID))
	if again.Fingerprint != resolution.Fingerprint {
		t.Fatalf("fingerprint unstable: %q then %q", resolution.Fingerprint, again.Fingerprint)
	}
}

func TestAgentDataScopeWebDeclaredDirect(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, func(w *contracts.Workspace) {
		w.BackendOrigins = []string{"http://127.0.0.1:8787", "https://api.example.com", "http://127.0.0.1"}
	})
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	req := nativeScopeRequest(device, workspace.WorkspaceID)
	req.Method = "web.click"
	req.Primitive = "web.click"
	req.DocumentURL = "HTTP://127.0.0.1:8787/cart"
	req.FrameURLs = []string{"http://127.0.0.1:80/frame", "https://api.example.com:443/widget"}
	resolution := resolveDataScope(t, server, req)
	if resolution.Scope != agentloop.ScopeResettableTest {
		t.Fatalf("web in-scope scope = %q reason %q, want resettableTest", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopeUndeclaredUnclassified(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)

	resolution := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID))
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_not_declared" {
		t.Fatalf("undeclared scope = %q reason %q", resolution.Scope, resolution.Reason)
	}

	declareDataScope(t, server, workspace.WorkspaceID, "reader")
	for _, mutate := range []func(*agentloop.ScopeRequest){
		func(req *agentloop.ScopeRequest) { req.AppID = "shop" },
		func(req *agentloop.ScopeRequest) { req.AppID = "" },
	} {
		req := nativeScopeRequest(device, workspace.WorkspaceID)
		mutate(&req)
		resolution := resolveDataScope(t, server, req)
		if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_not_declared" {
			t.Fatalf("app %q scope = %q reason %q, want unclassified not_declared", req.AppID, resolution.Scope, resolution.Reason)
		}
	}
}

func TestAgentDataScopePackageMismatch(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	foreground := nativeScopeRequest(device, workspace.WorkspaceID)
	foreground.ForegroundPackage = "com.example.other"
	resolution := resolveDataScope(t, server, foreground)
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_package_mismatch" {
		t.Fatalf("foreign foreground scope = %q reason %q", resolution.Scope, resolution.Reason)
	}

	system := nativeScopeRequest(device, workspace.WorkspaceID)
	system.ForegroundPackage = "com.android.systemui"
	resolution = resolveDataScope(t, server, system)
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_package_mismatch" {
		t.Fatalf("system foreground scope = %q reason %q", resolution.Scope, resolution.Reason)
	}

	noForeground := nativeScopeRequest(device, workspace.WorkspaceID)
	noForeground.ForegroundPackage = ""
	resolution = resolveDataScope(t, server, noForeground)
	if resolution.Scope != agentloop.ScopeResettableTest {
		t.Fatalf("target fallback scope = %q reason %q, want resettableTest", resolution.Scope, resolution.Reason)
	}

	none := noForeground
	none.Package = ""
	resolution = resolveDataScope(t, server, none)
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_receiver_unknown" {
		t.Fatalf("receiver-less scope = %q reason %q", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopePackageDriftStale(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.Apps["android"] = "dev.vilox.other"
	})
	resolution := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID))
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_declaration_stale" {
		t.Fatalf("drifted scope = %q reason %q, want unclassified declaration_stale", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopeOriginNotDeclared(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	for name, mutate := range map[string]func(*agentloop.ScopeRequest){
		"scheme mismatch": func(req *agentloop.ScopeRequest) { req.DocumentURL = "https://127.0.0.1:8787/" },
		"foreign host":    func(req *agentloop.ScopeRequest) { req.DocumentURL = "http://evil.example.com/" },
		"foreign frame":   func(req *agentloop.ScopeRequest) { req.FrameURLs = []string{"http://127.0.0.1:9999/frame"} },
		"substring host":  func(req *agentloop.ScopeRequest) { req.DocumentURL = "http://127.0.0.1.evil.com:8787/" },
		"non http scheme": func(req *agentloop.ScopeRequest) { req.DocumentURL = "ftp://127.0.0.1:8787/" },
		"malformed port":  func(req *agentloop.ScopeRequest) { req.DocumentURL = "http://127.0.0.1:abc/" },
	} {
		req := nativeScopeRequest(device, workspace.WorkspaceID)
		req.Method = "web.click"
		req.Primitive = "web.click"
		req.DocumentURL = "http://127.0.0.1:8787/"
		mutate(&req)
		resolution := resolveDataScope(t, server, req)
		if resolution.Scope != agentloop.ScopeUnclassified {
			t.Fatalf("%s scope = %q, want unclassified", name, resolution.Scope)
		}
	}
}

func TestAgentDataScopeEmptyDocumentURL(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	req := nativeScopeRequest(device, workspace.WorkspaceID)
	req.Method = "web.fill"
	req.Primitive = "web.fill"
	resolution := resolveDataScope(t, server, req)
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_document_origin_unverified" {
		t.Fatalf("empty document scope = %q reason %q", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopeNativeSkipsOriginCheck(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	req := nativeScopeRequest(device, workspace.WorkspaceID)
	req.DocumentURL = "http://evil.example.com/"
	resolution := resolveDataScope(t, server, req)
	if resolution.Scope != agentloop.ScopeResettableTest {
		t.Fatalf("native scope with foreign document fact = %q reason %q, want resettableTest", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopeFingerprintFollowsDeclaration(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")
	first := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID)).Fingerprint

	rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.Apps["ios:simulator"] = "com.example.reader.sim"
	})
	declareDataScope(t, server, workspace.WorkspaceID, "reader")
	second := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID)).Fingerprint
	if second == "" || second == first {
		t.Fatalf("fingerprint unchanged after redeclaration: %q then %q", first, second)
	}

	rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.BackendOrigins = []string{"http://127.0.0.1:8787", "http://127.0.0.1:9999"}
	})
	declareDataScope(t, server, workspace.WorkspaceID, "reader")
	third := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID)).Fingerprint
	if third == "" || third == second {
		t.Fatalf("fingerprint unchanged after origin redeclaration: %q then %q", second, third)
	}
}

func TestAgentDataScopePlatformMappingUnmatched(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, func(w *contracts.Workspace) {
		w.Apps = map[string]string{"harmony": "com.example.reader"}
	})
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	resolution := resolveDataScope(t, server, nativeScopeRequest(device, workspace.WorkspaceID))
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_package_mismatch" {
		t.Fatalf("harmony-only declaration on android = %q reason %q", resolution.Scope, resolution.Reason)
	}
}

func TestAgentDataScopeErrorsFailClosed(t *testing.T) {
	server, device := newDataScopeResolverServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	declareDataScope(t, server, workspace.WorkspaceID, "reader")

	if _, err := server.resolveAgentDataScope(context.Background(), agentloop.ScopeRequest{
		WorkspaceID: "ws-missing", DeviceID: device.DeviceID, AppID: "reader", Method: "device.act", Primitive: "tap",
	}); err == nil {
		t.Fatalf("missing workspace must return an error")
	}

	unknownDevice := nativeScopeRequest(device, workspace.WorkspaceID)
	unknownDevice.DeviceID = "device_missing"
	if _, err := server.resolveAgentDataScope(context.Background(), unknownDevice); err == nil {
		t.Fatalf("unknown device must return an error")
	}

	noDevice := nativeScopeRequest(device, workspace.WorkspaceID)
	noDevice.DeviceID = ""
	resolution, err := server.resolveAgentDataScope(context.Background(), noDevice)
	if err != nil {
		t.Fatalf("empty device id: %v", err)
	}
	if resolution.Scope != agentloop.ScopeUnclassified || resolution.Reason != "data_scope_device_unknown" {
		t.Fatalf("empty device id scope = %q reason %q", resolution.Scope, resolution.Reason)
	}
}

func TestNormalizeDataScopeOrigin(t *testing.T) {
	exact := func(raw, want string) {
		t.Helper()
		got, ok := normalizeDataScopeOrigin(raw)
		if !ok || got != want {
			t.Fatalf("normalize %q = %q ok %v, want %q", raw, got, ok, want)
		}
	}
	invalid := func(raw string) {
		t.Helper()
		if got, ok := normalizeDataScopeOrigin(raw); ok {
			t.Fatalf("normalize %q = %q, want invalid", raw, got)
		}
	}

	exact("http://127.0.0.1:8787", "http://127.0.0.1:8787")
	exact("http://127.0.0.1", "http://127.0.0.1:80")
	exact("http://127.0.0.1:80/path?q#f", "http://127.0.0.1:80")
	exact("https://API.Example.com", "https://api.example.com:443")
	exact("https://api.example.com:443/", "https://api.example.com:443")
	exact("http://user:pw@127.0.0.1:8787/", "http://127.0.0.1:8787")
	exact("http://[::1]:8787/", "http://::1:8787")

	invalid("")
	invalid("127.0.0.1:8787")
	invalid("//127.0.0.1:8787")
	invalid("about:blank")
	invalid("http:///path")
	invalid("http://127.0.0.1:abc/")
	invalid("http://127.0.0.1:0/")
	invalid("http://127.0.0.1:70000/")

	matched, ok := normalizeDataScopeOrigin("http://127.0.0.1:8787")
	if !ok {
		t.Fatalf("baseline normalize failed")
	}
	for _, variant := range []string{"HTTP://127.0.0.1:8787/page", "http://127.0.0.1:8787", "http://127.0.0.1:8787/other?x=1#y"} {
		normalized, ok := normalizeDataScopeOrigin(variant)
		if !ok || normalized != matched {
			t.Fatalf("%q must equal %q, got %q ok %v", variant, matched, normalized, ok)
		}
	}
	for _, variant := range []string{"https://127.0.0.1:8787", "http://127.0.0.1:8788", "http://127.0.0.2:8787", "http://127.0.0.1.evil.com:8787"} {
		normalized, ok := normalizeDataScopeOrigin(variant)
		if ok && normalized == matched {
			t.Fatalf("%q must not equal %q", variant, matched)
		}
	}
}
