package ios

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func bindProbeExecutor(t *testing.T, registry *providers.AgentRegistry, device contracts.Device, reply contracts.NativeExecutionReply) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/execute" {
			http.NotFound(w, r)
			return
		}
		var command contracts.NativeCommand
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if command.Operation != "probeNetwork" || command.Sequence == "" || command.SessionID != device.SessionID {
			http.Error(w, "unexpected probe command", http.StatusBadRequest)
			return
		}
		reply.RequestID = command.RequestID
		reply.SessionID = command.SessionID
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatalf("new agent: %v", err)
	}
	if err := registry.Bind(device, agent); err != nil {
		t.Fatalf("bind agent: %v", err)
	}
}

func physicalProbeDevice() contracts.Device {
	return contracts.Device{DeviceID: "device-test", Platform: "ios", Kind: "physical", SessionID: "session-test"}
}

func TestVerifyCaptureProxyAcceptsViloxCAResponse(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "completed",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			StatusCode:  200,
			BodyBytes:   321,
			ContentType: "application/x-x509-ca-cert",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	if err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1"); err != nil {
		t.Fatalf("verify capture proxy: %v", err)
	}
}

func TestVerifyCaptureProxyRejectsNonCaptureResponse(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "completed",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			StatusCode:  200,
			BodyBytes:   12,
			ContentType: "text/html; charset=utf-8",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "IOS_PROXY_UNREACHABLE") {
		t.Fatalf("expected IOS_PROXY_UNREACHABLE, got %v", err)
	}
	if !strings.Contains(err.Error(), "配置代理") || !strings.Contains(err.Error(), "192.0.2.10:9107") {
		t.Fatalf("expected actionable proxy guidance, got %v", err)
	}
}

func TestVerifyCaptureProxyRejectsExecutorFailure(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "failed",
		Code:   "NATIVE_NETWORK_PROBE_FAILED",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			Error: "NSURLErrorDomain -1003",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "NSURLErrorDomain -1003") {
		t.Fatalf("expected probe failure detail, got %v", err)
	}
}

func TestVerifyCaptureProxyRequiresPreparedSession(t *testing.T) {
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: providers.NewRegistry()}}
	device := physicalProbeDevice()
	device.SessionID = ""
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "prepare this iPhone") {
		t.Fatalf("expected preparation guidance, got %v", err)
	}
}

func TestVerifyCaptureProxyRequiresSequence(t *testing.T) {
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: providers.NewRegistry()}}
	err := provider.VerifyCaptureProxy(context.Background(), physicalProbeDevice(), "192.0.2.10:9107", "")
	if err == nil || !strings.Contains(err.Error(), "native execution sequence unavailable") {
		t.Fatalf("expected sequence failure, got %v", err)
	}
}

func iosNode(nodeID, text string, children ...contracts.UINode) contracts.UINode {
	return contracts.UINode{NodeID: nodeID, Text: text, Bounds: []int64{0, 40, 390, 84}, Enabled: true, Children: children}
}

func iosRoleNode(nodeID, role, text string, children ...contracts.UINode) contracts.UINode {
	node := iosNode(nodeID, text, children...)
	node.Role = &role
	return node
}

func iosObservation(nodes ...contracts.UINode) providers.RawObservation {
	complete := true
	return providers.RawObservation{
		Projection:    contracts.ObserveTree,
		Tree:          nodes,
		TreeStructure: "hierarchical",
		TreeComplete:  &complete,
		SessionID:     "session-test",
		AppContext:    settingsApp,
	}
}

func TestSettingsRootAndWiFiListRecognition(t *testing.T) {
	root := iosObservation(iosRoleNode("wifi-row", "cell", "无线局域网"))
	if !settingsRootVisible(root) {
		t.Fatal("expected settings root to be visible")
	}
	if settingsWiFiListVisible(root) {
		t.Fatal("root must not be treated as the Wi-Fi list")
	}
	list := iosObservation(iosRoleNode("wifi-switch", "switch", "无线局域网"))
	if !settingsWiFiListVisible(list) {
		t.Fatal("expected Wi-Fi list to be visible")
	}
}

func TestConnectedNetworkDetailEntryUsesSelectedCellButton(t *testing.T) {
	selected := true
	buttonRole := "button"
	cellRole := "cell"
	child := iosRoleNode("more-info", "button", "更多信息")
	cell := iosRoleNode("selected-network", "cell", "bilibili-office-mobile", child)
	cell.Selected = &selected
	child.Role = &buttonRole
	cell.Role = &cellRole
	page := iosObservation(cell)
	selector := connectedNetworkDetailEntry(page)
	if selector == nil {
		t.Fatal("expected connected network detail selector")
	}
	encoded, err := json.Marshal(selector)
	if err != nil {
		t.Fatalf("marshal selector: %v", err)
	}
	if !strings.Contains(string(encoded), "descendant") || !strings.Contains(string(encoded), "更多信息") {
		t.Fatalf("unexpected detail selector %s", encoded)
	}
}

func iosWithVisible(node contracts.UINode, visible bool) contracts.UINode {
	node.Visible = &visible
	return node
}

func TestSettingsRootRecognizesRealWiFiButtonShape(t *testing.T) {
	wifi := iosRoleNode("wifi-button", "button", "无线局域网、bilibili-office-mobile")
	wifi.ID = "com.apple.settings.wifi"
	page := iosObservation(wifi)
	if !settingsRootVisible(page) {
		t.Fatal("expected real settings root Wi-Fi button to be recognized")
	}
	if settingsWiFiListVisible(page) {
		t.Fatal("settings root must not be confused with the Wi-Fi list")
	}
}

func TestConnectedNetworkDetailEntryIgnoresAccessoryVisibilityFact(t *testing.T) {
	selected := true
	invisible := false
	cell := iosRoleNode("selected-network", "cell", "bilibili-office-mobile, 安全网络, 信号强度3格，共3格")
	cell.Selected = &selected
	button := iosRoleNode("more-info", "button", "更多信息")
	button.Visible = &invisible
	cell.Children = append(cell.Children, button)
	page := iosObservation(cell)
	selector := connectedNetworkDetailEntry(page)
	if selector == nil {
		t.Fatal("expected connected network detail selector despite invisible accessory fact")
	}
	encoded, err := json.Marshal(selector)
	if err != nil {
		t.Fatalf("marshal selector: %v", err)
	}
	if !strings.Contains(string(encoded), `"selected":true`) || !strings.Contains(string(encoded), "更多信息") {
		t.Fatalf("unexpected detail selector %s", encoded)
	}
}

func TestWiFiRowSelectorUsesStableSettingsIDOnly(t *testing.T) {
	encoded, err := json.Marshal(wifiRowSelector())
	if err != nil {
		t.Fatalf("marshal wifi selector: %v", err)
	}
	if !strings.Contains(string(encoded), "com.apple.settings.wifi") {
		t.Fatalf("wifi selector lost stable settings id: %s", encoded)
	}
	if strings.Contains(string(encoded), "hasText") {
		t.Fatalf("wifi selector must not use ambiguous Wi-Fi-list cell text fallback: %s", encoded)
	}
}

func TestConnectedNetworkDetailEntryUsesLabelFallback(t *testing.T) {
	selected := true
	cell := iosRoleNode("selected-network", "cell", "bilibili-office-mobile, 安全网络, 信号强度3格，共3格")
	cell.Selected = &selected
	button := iosRoleNode("more-info", "button", "")
	label := "更多信息"
	button.Label = &label
	cell.Children = append(cell.Children, button)
	selector := connectedNetworkDetailEntry(iosObservation(cell))
	if selector == nil {
		t.Fatal("expected connected network detail selector for accessory label")
	}
	encoded, err := json.Marshal(selector)
	if err != nil {
		t.Fatalf("marshal selector: %v", err)
	}
	if !strings.Contains(string(encoded), `"label":"更多信息"`) {
		t.Fatalf("detail selector lacks label fallback: %s", encoded)
	}
}

func TestConfigureProxyVisibilityTracksOwningCellNotCollapsedText(t *testing.T) {
	collapsedCell := iosWithVisible(iosRoleNode("configure-cell", "cell", ""), false)
	collapsedCell.Children = append(collapsedCell.Children,
		iosWithVisible(iosRoleNode("configure-text", "generic", "配置代理"), true),
		iosWithVisible(iosRoleNode("configure-value", "generic", "关闭"), true),
	)
	page := iosObservation(collapsedCell)
	if selectorVisible(page, configureProxySelector()) {
		t.Fatal("collapsed static text must not count as an actionable Configure Proxy row")
	}
	visibleCell := iosWithVisible(iosRoleNode("configure-cell", "cell", ""), true)
	visibleCell.Children = append(visibleCell.Children,
		iosWithVisible(iosRoleNode("configure-text", "generic", "配置代理"), true),
		iosWithVisible(iosRoleNode("configure-value", "generic", "关闭"), true),
	)
	if !selectorVisible(iosObservation(visibleCell), configureProxySelector()) {
		t.Fatal("visible Configure Proxy row was not recognized")
	}
}

func TestReadProxyDetailSummaryFromRealDetailShape(t *testing.T) {
	cell := iosWithVisible(iosRoleNode("configure-cell", "cell", ""), true)
	cell.Children = append(cell.Children,
		iosRoleNode("chevron", "button", "chevron"),
		iosRoleNode("configure-text", "generic", "配置代理"),
		iosRoleNode("configure-value", "generic", "关闭"),
	)
	summary, ok := readProxyDetailSummary(iosObservation(cell))
	if !ok || !summary.Off || summary.Manual {
		t.Fatalf("expected off proxy summary, got %+v ok=%v", summary, ok)
	}
}

func TestReadProxyUIStateManualConfigured(t *testing.T) {
	manualSelected := true
	serverEditable := true
	portEditable := true
	serverLabel := "服务器"
	portLabel := "端口"
	manual := iosRoleNode("manual", "cell", "手动")
	manual.Selected = &manualSelected
	server := iosNode("server", "10.0.0.2")
	server.Editable = &serverEditable
	server.Label = &serverLabel
	port := iosNode("port", "9107")
	port.Editable = &portEditable
	port.Label = &portLabel
	state, ok := readProxyUIState(iosObservation(manual, iosRoleNode("off", "cell", "关闭"), server, port))
	if !ok {
		t.Fatal("expected proxy page state")
	}
	if !state.Manual || state.Off || !state.Configured || state.Host != "10.0.0.2" || state.Port != "9107" {
		t.Fatalf("unexpected proxy state %+v", state)
	}
}

func TestReadProxyUIStateOff(t *testing.T) {
	offSelected := true
	off := iosRoleNode("off", "cell", "关闭")
	off.Selected = &offSelected
	state, ok := readProxyUIState(iosObservation(off, iosRoleNode("manual", "cell", "手动")))
	if !ok {
		t.Fatal("expected proxy page state")
	}
	if !state.Off || state.Manual || state.Configured {
		t.Fatalf("unexpected off state %+v", state)
	}
}

func TestReadProxyUIStateRejectsNetworkDetailSummaryShape(t *testing.T) {
	configure := iosRoleNode("configure-cell", "cell", "")
	configure.Children = append(configure.Children,
		iosRoleNode("configure-text", "generic", "配置代理"),
		iosRoleNode("configure-value", "generic", "关闭"),
	)
	if _, ok := readProxyUIState(iosObservation(configure)); ok {
		t.Fatal("network detail summary must not be mistaken for the proxy editor")
	}
}

func TestProxyModeInferenceUsesManualFieldsWhenCheckmarkMissing(t *testing.T) {
	serverEditable := true
	server := iosNode("server", "192.0.2.11")
	server.Editable = &serverEditable
	label := "服务器"
	server.Label = &label
	page := iosObservation(iosRoleNode("off", "cell", "关闭"), iosRoleNode("manual", "cell", "手动"), server)
	state, ok := readProxyUIState(page)
	if !ok {
		t.Fatal("expected editor state")
	}
	if state.ModeVisible {
		t.Fatal("fixture intentionally has no selected mode fact")
	}
	if state.Host != "192.0.2.11" {
		t.Fatalf("expected manual server field, got %+v", state)
	}
}

func TestReadProxyUIStateAutoSelected(t *testing.T) {
	autoSelected := true
	auto := iosRoleNode("auto", "cell", "自动")
	auto.Selected = &autoSelected
	state, ok := readProxyUIState(iosObservation(auto, iosRoleNode("off", "cell", "关闭"), iosRoleNode("manual", "cell", "手动")))
	if !ok {
		t.Fatal("expected proxy page state")
	}
	if !state.Auto || state.Off || state.Manual || !state.ModeVisible {
		t.Fatalf("unexpected auto state %+v", state)
	}
}

func TestReadProxyUIStateUsesRowCheckmarkShape(t *testing.T) {
	off := iosRoleNode("off", "cell", "")
	off.Children = append(off.Children,
		iosRoleNode("off-text", "generic", "关闭"),
		iosRoleNode("off-check", "img", "已选择"),
	)
	off.Children[1].ID = "checkmark"
	state, ok := readProxyUIState(iosObservation(off, iosRoleNode("manual", "cell", "手动")))
	if !ok {
		t.Fatal("expected proxy page state")
	}
	if !state.Off || state.Manual || !state.ModeVisible {
		t.Fatalf("unexpected checkmark state %+v", state)
	}
}

func TestManualProxyWriteAllowedProtectsUserEndpoint(t *testing.T) {
	desired := proxyUIState{Host: "192.0.2.10", Port: "9107"}
	for name, current := range map[string]proxyUIState{
		"different-host": {Host: "192.0.2.11", Port: "9107"},
		"different-port": {Host: "192.0.2.10", Port: "9108"},
		"partial-host":   {Host: "192.0.2.11"},
		"partial-port":   {Port: "9108"},
	} {
		if manualProxyWriteAllowed(current, desired) {
			t.Fatalf("%s must not be overwritten", name)
		}
	}
	for name, current := range map[string]proxyUIState{
		"empty":      {},
		"exact-own":  {Host: "192.0.2.10", Port: "9107"},
		"host-empty": {Port: ""},
	} {
		if !manualProxyWriteAllowed(current, desired) {
			t.Fatalf("%s should be writable", name)
		}
	}
}

func TestSplitIOSProxyAddress(t *testing.T) {
	host, port, err := splitIOSProxyAddress("192.168.1.20:9107")
	if err != nil || host != "192.168.1.20" || port != "9107" {
		t.Fatalf("unexpected parse result host=%q port=%q err=%v", host, port, err)
	}
	for _, invalid := range []string{"", "localhost", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:abc"} {
		if _, _, err := splitIOSProxyAddress(invalid); err == nil {
			t.Fatalf("expected invalid address %q to fail", invalid)
		}
	}
}

func TestProxySelectorsUsePortableFilterShape(t *testing.T) {
	for name, selector := range map[string]any{
		"wifi":      wifiRowSelector(),
		"configure": configureProxySelector(),
		"manual":    manualProxySelector(),
		"off":       offProxySelector(),
		"save":      saveProxySelector(),
	} {
		encoded, err := json.Marshal(selector)
		if err != nil {
			t.Fatalf("marshal %s selector: %v", name, err)
		}
		if strings.Contains(string(encoded), "nodeId") || strings.Contains(string(encoded), `"mode":"regex"`) {
			t.Fatalf("%s selector is not portable: %s", name, encoded)
		}
	}
}

func TestSettingsActParamsAreValidNativeActRequest(t *testing.T) {
	params := map[string]any{
		"protocolVersion":  contracts.NativeProtocolVersion,
		"actionId":         "ios-proxy-open-wifi-1",
		"sessionId":        "session-test",
		"sequence":         "1",
		"app":              settingsApp,
		"target":           map[string]any{"selector": wifiRowSelector()},
		"action":           map[string]any{"kind": "tap"},
		"timeoutMs":        int64(10000),
		"capture":          "none",
		"followForeground": true,
	}
	if err := contracts.Validate("NativeActRequest", params); err != nil {
		t.Fatalf("settings tap request invalid: %v", err)
	}
	params["target"] = map[string]any{"selector": serverFieldSelector()}
	params["action"] = map[string]any{"kind": "type", "text": "192.0.2.10", "mode": "replace"}
	params["verify"] = map[string]any{"kind": "valueEquals", "value": "192.0.2.10"}
	if err := contracts.Validate("NativeActRequest", params); err != nil {
		t.Fatalf("settings type request invalid: %v", err)
	}
	params["target"] = nil
	delete(params, "target")
	params["action"] = map[string]any{"kind": "scrollUntil", "until": configureProxySelector(), "direction": "up", "maxSwipes": int64(6)}
	delete(params, "verify")
	if err := contracts.Validate("NativeActRequest", params); err != nil {
		t.Fatalf("settings scroll request invalid: %v", err)
	}
	selected := true
	cell := iosRoleNode("selected-network", "cell", "bilibili-office-mobile")
	cell.Selected = &selected
	cell.Children = append(cell.Children, iosRoleNode("more-info", "button", "更多信息"))
	params["target"] = map[string]any{"selector": connectedNetworkDetailEntry(iosObservation(cell))}
	params["action"] = map[string]any{"kind": "tap"}
	if err := contracts.Validate("NativeActRequest", params); err != nil {
		t.Fatalf("network detail tap request invalid: %v", err)
	}
	params["target"] = map[string]any{"selector": serverFieldSelector()}
	params["action"] = map[string]any{"kind": "type", "text": "192.0.2.10", "mode": "replace"}
	params["verify"] = map[string]any{"kind": "valueEquals", "value": "192.0.2.10"}
	if err := contracts.Validate("NativeActRequest", params); err != nil {
		t.Fatalf("descendant server field type request invalid: %v", err)
	}
}

func TestSequencedProxyInterfacesMatchNetplane(t *testing.T) {
	var provider any = &Provider{}
	if _, ok := provider.(interface {
		SetDeviceProxyWithSequence(context.Context, contracts.Device, string, string, func(string) (string, error)) error
	}); !ok {
		t.Fatal("Provider does not implement netplane SetDeviceProxyWithSequence interface")
	}
	if _, ok := provider.(interface {
		ClearDeviceProxyWithSequence(context.Context, contracts.Device, string, string, func(string) (string, error)) error
	}); !ok {
		t.Fatal("Provider does not implement netplane ClearDeviceProxyWithSequence interface")
	}
}

func TestFirstSequenceThenAllocateConsumesInitialFirst(t *testing.T) {
	calls := 0
	next := firstSequenceThenAllocate("41", func(deviceID string) (string, error) {
		calls++
		if deviceID != "device-test" {
			t.Fatalf("unexpected allocation device %q", deviceID)
		}
		return "42", nil
	})
	for index, want := range []string{"41", "42", "42"} {
		got, err := next("device-test")
		if err != nil {
			t.Fatalf("sequence %d: %v", index, err)
		}
		if got != want {
			t.Fatalf("sequence %d = %q, want %q", index, got, want)
		}
	}
	if calls != 2 {
		t.Fatalf("allocator calls = %d, want 2", calls)
	}
}

func TestUnsequencedPhysicalProxyEntryFailsClosed(t *testing.T) {
	provider := &Provider{}
	device := physicalProbeDevice()
	if err := provider.SetDeviceProxy(context.Background(), device, "192.0.2.10:9107"); err == nil || !strings.Contains(err.Error(), "IOS_PROXY_SEQUENCE_ALLOCATOR_UNAVAILABLE") {
		t.Fatalf("expected sequenced allocator failure, got %v", err)
	}
	if err := provider.ClearDeviceProxy(context.Background(), device); err == nil || !strings.Contains(err.Error(), "IOS_PROXY_SEQUENCE_ALLOCATOR_UNAVAILABLE") {
		t.Fatalf("expected sequenced allocator failure, got %v", err)
	}
	simulator := device
	simulator.Kind = "simulator"
	if err := provider.SetDeviceProxy(context.Background(), simulator, "192.0.2.10:9107"); err != nil {
		t.Fatalf("simulator set should remain netplane-owned no-op: %v", err)
	}
	if err := provider.ClearDeviceProxy(context.Background(), simulator); err != nil {
		t.Fatalf("simulator clear should remain netplane-owned no-op: %v", err)
	}
}

func proxyStateTestProvider(t *testing.T) (*Provider, contracts.Device) {
	t.Helper()
	provider := &Provider{StateRoot: t.TempDir()}
	device := physicalProbeDevice()
	device.PlatformIdentityRef = "iphone-identity"
	return provider, device
}

func noProxyWrites(t *testing.T) func(context.Context, contracts.Device, func(string) (string, error), proxyUIState) error {
	t.Helper()
	return func(context.Context, contracts.Device, func(string) (string, error), proxyUIState) error {
		t.Fatal("proxy UI write must not run")
		return nil
	}
}

func recordingProxyWriter(writes *[]proxyUIState, err error) func(context.Context, contracts.Device, func(string) (string, error), proxyUIState) error {
	return func(_ context.Context, _ contracts.Device, _ func(string) (string, error), desired proxyUIState) error {
		*writes = append(*writes, desired)
		return err
	}
}

func TestSetOwnedProxyPreservesExactUserEndpointWithoutState(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Manual: true, ModeVisible: true, Host: "192.0.2.10", Port: "9107"}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	if err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, noProxyWrites(t)); err != nil {
		t.Fatalf("exact user endpoint should be accepted without a write: %v", err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); ok {
		t.Fatal("user-owned exact endpoint must not become Vilox-owned state")
	}
}

func TestSetOwnedProxyTreatsManualFieldsWithoutCheckmarkAsUserOwned(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Manual: true, Host: "192.0.2.11", Port: "9108"}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, noProxyWrites(t))
	if err == nil || !strings.Contains(err.Error(), "IOS_PROXY_USER_CONFIGURATION_PRESENT") {
		t.Fatalf("expected user-configuration protection, got %v", err)
	}
}

func TestClearOwnedProxyWithoutStateDoesNotEraseExactEndpoint(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Manual: true, ModeVisible: true, Host: "192.0.2.10", Port: "9107"}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	if err := provider.clearOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, noProxyWrites(t)); err != nil {
		t.Fatalf("stateless exact endpoint must be preserved: %v", err)
	}
}

func TestSetOwnedProxyWritesOffOriginalAndPersistsOwnership(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Off: true, ModeVisible: true}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	var writes []proxyUIState
	if err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, recordingProxyWriter(&writes, nil)); err != nil {
		t.Fatalf("write capture proxy: %v", err)
	}
	if len(writes) != 1 || writes[0].Host != desired.Host || writes[0].Port != desired.Port {
		t.Fatalf("unexpected writes %+v", writes)
	}
	state, ok := provider.loadProxyState(device.PlatformIdentityRef)
	if !ok {
		t.Fatal("expected durable ownership state")
	}
	if state.OriginalMode != "off" || state.WrittenHost != desired.Host || state.WrittenPort != desired.Port {
		t.Fatalf("unexpected ownership state %+v", state)
	}
}

func TestSetOwnedProxyDoesNotPersistWhenWriteFails(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Off: true, ModeVisible: true}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	var writes []proxyUIState
	writeErr := errors.New("write failed")
	if err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, recordingProxyWriter(&writes, writeErr)); !errors.Is(err, writeErr) {
		t.Fatalf("expected write failure, got %v", err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); ok {
		t.Fatal("failed device write must not become Vilox-owned state")
	}
}

func TestSetOwnedProxyAttemptsOriginalRollbackWhenWriteFails(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	current := proxyUIState{Off: true, ModeVisible: true}
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	writeErr := errors.New("write failed")
	calls := 0
	writer := func(_ context.Context, _ contracts.Device, _ func(string) (string, error), value proxyUIState) error {
		calls++
		if calls == 1 {
			if !value.Manual || value.Host != desired.Host || value.Port != desired.Port {
				t.Fatalf("first write should apply desired manual endpoint, got %+v", value)
			}
			return writeErr
		}
		if !value.Off {
			t.Fatalf("rollback should restore original Off state, got %+v", value)
		}
		return nil
	}
	if err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, writer); !errors.Is(err, writeErr) {
		t.Fatalf("expected write failure, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected desired write plus rollback, got %d calls", calls)
	}
}

func TestSetOwnedProxyReusesViloxEndpointAfterRestart(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	state := deviceProxyState{OriginalMode: "off", WrittenHost: desired.Host, WrittenPort: desired.Port}
	if err := provider.saveProxyState(device.PlatformIdentityRef, state); err != nil {
		t.Fatal(err)
	}
	current := proxyUIState{Manual: true, ModeVisible: true, Host: desired.Host, Port: desired.Port}
	if err := provider.setOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, noProxyWrites(t)); err != nil {
		t.Fatalf("owned endpoint should be idempotent after restart: %v", err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); !ok {
		t.Fatal("owned endpoint state must survive idempotent reuse")
	}
}

func TestClearOwnedProxyRestoresOriginalOff(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	state := deviceProxyState{OriginalMode: "off", WrittenHost: desired.Host, WrittenPort: desired.Port}
	if err := provider.saveProxyState(device.PlatformIdentityRef, state); err != nil {
		t.Fatal(err)
	}
	current := proxyUIState{Manual: true, ModeVisible: true, Host: desired.Host, Port: desired.Port}
	var writes []proxyUIState
	if err := provider.clearOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, recordingProxyWriter(&writes, nil)); err != nil {
		t.Fatalf("clear owned proxy: %v", err)
	}
	if len(writes) != 1 || !writes[0].Off {
		t.Fatalf("expected one Off restore write, got %+v", writes)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); ok {
		t.Fatal("ownership state must be consumed after restore")
	}
}

func TestClearOwnedProxyKeepsUserChangedEndpointAndConsumesState(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	state := deviceProxyState{OriginalMode: "off", WrittenHost: desired.Host, WrittenPort: desired.Port}
	if err := provider.saveProxyState(device.PlatformIdentityRef, state); err != nil {
		t.Fatal(err)
	}
	current := proxyUIState{Manual: true, ModeVisible: true, Host: "192.0.2.10", Port: "9200"}
	if err := provider.clearOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, noProxyWrites(t)); err != nil {
		t.Fatalf("user-changed endpoint should stop ownership cleanup without error: %v", err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); ok {
		t.Fatal("stale ownership state must be consumed")
	}
}

func TestClearOwnedProxyKeepsStateWhenRestoreWriteFails(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	state := deviceProxyState{OriginalMode: "off", WrittenHost: desired.Host, WrittenPort: desired.Port}
	if err := provider.saveProxyState(device.PlatformIdentityRef, state); err != nil {
		t.Fatal(err)
	}
	current := proxyUIState{Manual: true, ModeVisible: true, Host: desired.Host, Port: desired.Port}
	writeErr := errors.New("restore failed")
	var writes []proxyUIState
	if err := provider.clearOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, recordingProxyWriter(&writes, writeErr)); !errors.Is(err, writeErr) {
		t.Fatalf("expected restore failure, got %v", err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); !ok {
		t.Fatal("ownership state must survive a failed restore")
	}
}

func TestClearOwnedProxyRestoresOriginalManualEndpoint(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	desired := proxyUIState{Configured: true, Manual: true, Host: "192.0.2.10", Port: "9107"}
	state := deviceProxyState{OriginalMode: "manual", OriginalHost: "10.0.0.9", OriginalPort: "8080", WrittenHost: desired.Host, WrittenPort: desired.Port}
	if err := provider.saveProxyState(device.PlatformIdentityRef, state); err != nil {
		t.Fatal(err)
	}
	current := proxyUIState{Manual: true, ModeVisible: true, Host: desired.Host, Port: desired.Port}
	var writes []proxyUIState
	if err := provider.clearOwnedProxyUIStateWithWriter(context.Background(), device, nil, device.PlatformIdentityRef, current, desired, recordingProxyWriter(&writes, nil)); err != nil {
		t.Fatalf("clear owned proxy to original manual endpoint: %v", err)
	}
	if len(writes) != 1 || !writes[0].Manual || writes[0].Host != "10.0.0.9" || writes[0].Port != "8080" {
		t.Fatalf("expected explicit Manual restore write, got %+v", writes)
	}
}

func TestProxyStateFileIsAtomicAndPerIdentity(t *testing.T) {
	provider, device := proxyStateTestProvider(t)
	first := deviceProxyState{OriginalMode: "off", WrittenHost: "192.0.2.10", WrittenPort: "9107"}
	second := deviceProxyState{OriginalMode: "manual", OriginalHost: "10.0.0.9", OriginalPort: "8080", WrittenHost: "192.0.2.11", WrittenPort: "9108"}
	if err := provider.saveProxyState(device.PlatformIdentityRef, first); err != nil {
		t.Fatal(err)
	}
	if err := provider.saveProxyState("other-device", second); err != nil {
		t.Fatal(err)
	}
	got, ok := provider.loadProxyState(device.PlatformIdentityRef)
	if !ok || got != first {
		t.Fatalf("unexpected first state %+v ok=%v", got, ok)
	}
	got, ok = provider.loadProxyState("other-device")
	if !ok || got != second {
		t.Fatalf("unexpected second state %+v ok=%v", got, ok)
	}
	raw, err := os.ReadFile(filepath.Join(provider.StateRoot, deviceProxyStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "other-device") || !strings.Contains(string(raw), device.PlatformIdentityRef) {
		t.Fatalf("state file missing identities: %s", raw)
	}
	if err := provider.deleteProxyState(device.PlatformIdentityRef); err != nil {
		t.Fatal(err)
	}
	if _, ok := provider.loadProxyState(device.PlatformIdentityRef); ok {
		t.Fatal("deleted identity still present")
	}
	if _, ok := provider.loadProxyState("other-device"); !ok {
		t.Fatal("delete must retain other identities")
	}
}
