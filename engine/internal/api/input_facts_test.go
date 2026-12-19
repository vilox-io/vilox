package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
)

type inputFactsProvider struct {
	device contracts.Device
	reply  contracts.NativeExecutionReply
	err    error
	calls  int
}

func (p *inputFactsProvider) Platform() string { return "android" }

func (p *inputFactsProvider) Discover(context.Context, ...contracts.Device) (providers.Discovery, error) {
	return providers.Discovery{Devices: []contracts.Device{p.device}}, nil
}

func (p *inputFactsProvider) PlanPreparation(_ context.Context, record contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	record.CandidateDevice.SessionID = "session-test"
	return record, nil
}

func (p *inputFactsProvider) ExecutePreparation(context.Context, contracts.PreparationRecord, int) (providers.PreparationResult, error) {
	return providers.PreparationResult{}, nil
}

func (p *inputFactsProvider) AppContext(context.Context, contracts.Device) (string, error) {
	return "dev.example.app", nil
}

func (p *inputFactsProvider) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	return providers.RawObservation{}, nil
}

func (p *inputFactsProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.calls++
	return p.reply, p.err
}

func (p *inputFactsProvider) Reset(context.Context, contracts.Device, providers.ResetRequest) error {
	return nil
}

func (p *inputFactsProvider) SetDeviceProxy(context.Context, contracts.Device, string) error {
	return nil
}

func (p *inputFactsProvider) ClearDeviceProxy(context.Context, contracts.Device) error {
	return nil
}

func (p *inputFactsProvider) InstallDeviceCA(context.Context, contracts.Device, string) (bool, error) {
	return false, nil
}

func prepareInputFactsAuthority(t *testing.T, provider *inputFactsProvider) *authority.Authority {
	t.Helper()
	auth := authority.New([]providers.Provider{provider})
	if _, err := auth.PrepareDevice(context.Background(), provider.device.DeviceID, providers.Preparation{WorkspaceID: "workspace_input_facts"}); err != nil {
		t.Fatalf("prepare input facts device: %v", err)
	}
	return auth
}

func inputFactsWorkspace(t *testing.T, db *store.Store) string {
	t.Helper()
	workspace := contracts.Workspace{
		WorkspaceID: "workspace_input_facts",
		Name:        "input facts",
		Root:        t.TempDir(),
		Apps:        map[string]string{"android": "dev.example.app"},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
		CreatedAt:   store.Now(),
	}
	if err := db.Put(context.Background(), "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	return workspace.WorkspaceID
}

func TestDeviceActRPCReturnsStructuredSettlementFacts(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := inputFactsWorkspace(t, db)
	provider := &inputFactsProvider{
		device: contracts.Device{DeviceID: "device_input_facts", Platform: "android", Kind: "simulator", PlatformIdentityRef: "android:emulator-input-facts"},
		reply: contracts.NativeExecutionReply{
			RequestID: "act-1", SessionID: "session-test", Status: "completed",
			Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "applied"},
		},
	}
	server := &Server{Store: db, Authority: prepareInputFactsAuthority(t, provider)}
	_, response := callRPC(t, server, transportIdentity{Verified: true}, "program", "", contracts.APIRequest{
		Method:      "device.act",
		WorkspaceID: workspace,
		Params:      map[string]any{"deviceId": provider.device.DeviceID, "action": "tap", "x": 10, "y": 20},
	})
	if response.Error.Code != "" {
		t.Fatalf("device.act error = %q %q", response.Error.Code, response.Error.Message)
	}
	result, ok := response.Result.(map[string]any)
	if !ok {
		t.Fatalf("device.act result = %#v, want object", response.Result)
	}
	for key, want := range map[string]any{
		"ok": true, "outcome": "applied", "status": "completed", "partial": false, "effect": "applied", "code": "", "written": true,
	} {
		if result[key] != want {
			t.Fatalf("result[%q] = %#v, want %#v; result=%#v", key, result[key], want, result)
		}
	}
	execution, ok := result["execution"].(map[string]any)
	if !ok || execution["act"] == nil {
		t.Fatalf("raw execution was not preserved: %#v", result)
	}
	if provider.calls != 1 {
		t.Fatalf("provider execute calls = %d, want exactly one send", provider.calls)
	}
}

func TestDeviceActRPCUnsettledCompletionCarriesFactsInErrorData(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := inputFactsWorkspace(t, db)
	provider := &inputFactsProvider{
		device: contracts.Device{DeviceID: "device_input_facts", Platform: "android", Kind: "simulator", PlatformIdentityRef: "android:emulator-input-facts"},
		reply: contracts.NativeExecutionReply{
			RequestID: "act-1", SessionID: "session-test", Status: "completed", Partial: true, Code: "TEXT_MUTATION_UNCONFIRMED",
			Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "unknown"},
		},
	}
	server := &Server{Store: db, Authority: prepareInputFactsAuthority(t, provider)}
	_, response := callRPC(t, server, transportIdentity{Verified: true}, "program", "", contracts.APIRequest{
		Method:      "device.act",
		WorkspaceID: workspace,
		Params:      map[string]any{"deviceId": provider.device.DeviceID, "action": "type", "text": "hello"},
	})
	if response.Error.Code != "TEXT_MUTATION_UNCONFIRMED" {
		t.Fatalf("device.act error = %q %q, want TEXT_MUTATION_UNCONFIRMED", response.Error.Code, response.Error.Message)
	}
	data, ok := response.Error.Data.(map[string]any)
	if !ok {
		t.Fatalf("error data = %#v, want object", response.Error.Data)
	}
	for key, want := range map[string]any{
		"outcome": "unknown", "status": "completed", "partial": true, "effect": "unknown", "code": "TEXT_MUTATION_UNCONFIRMED", "written": true,
	} {
		if data[key] != want {
			t.Fatalf("error data[%q] = %#v, want %#v; data=%#v", key, data[key], want, data)
		}
	}
	if _, ok := data["execution"].(map[string]any); !ok {
		t.Fatalf("raw execution was not preserved in error data: %#v", data)
	}
	if provider.calls != 1 {
		t.Fatalf("provider execute calls = %d, want exactly one send", provider.calls)
	}
}

type inputFactsAdapter struct {
	browser *inputFactsBrowser
}

func (a *inputFactsAdapter) Open(context.Context, contracts.Device, string, webview.Options) (webview.Browser, error) {
	return a.browser, nil
}

type inputFactsBrowser struct {
	page *inputFactsPage
}

func (b *inputFactsBrowser) Targets(context.Context) (webview.Inventory, error) {
	return webview.Inventory{Targets: []webview.Target{{TargetID: "target-1", App: "dev.example.app", URL: "https://example.test/form", Title: "form"}}}, nil
}

func (b *inputFactsBrowser) Attach(context.Context, webview.Inventory, string) (webview.Page, error) {
	return b.page, nil
}

func (b *inputFactsBrowser) Close() error { return nil }

type inputFactsPage struct {
	actionPhase string
	actionError error
	calls       int
}

func protocolObject(id string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"result":{"objectId":%q}}`, id))
}

func protocolValue(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	raw, err := json.Marshal(map[string]any{"result": map[string]any{"value": json.RawMessage(encoded)}})
	if err != nil {
		panic(err)
	}
	return raw
}

func (p *inputFactsPage) Call(_ context.Context, method string, params map[string]any, _ bool) (json.RawMessage, error) {
	p.calls++
	if method != "Runtime.evaluate" && method != "Runtime.callFunctionOn" {
		return nil, errors.New("unexpected protocol method " + method)
	}
	declaration, _ := params["functionDeclaration"].(string)
	switch {
	case method == "Runtime.evaluate":
		return protocolObject("document-1"), nil
	case strings.Contains(declaration, "const all=query"):
		return protocolObject("capture-object-1"), nil
	case strings.Contains(declaration, "return this.snapshot"):
		return protocolValue(map[string]any{
			"complete": true,
			"total":    1,
			"elements": []map[string]any{{
				"nodeId": "node-1", "tag": "BUTTON", "id": "ok", "text": "OK",
				"textComplete": true, "valueAvailable": false, "enabled": true, "visible": true,
				"editable": false, "focused": false, "bounds": map[string]any{"x": 1, "y": 1, "width": 20, "height": 10},
			}},
		}), nil
	case strings.Contains(declaration, "capture.snapshot"):
		if p.actionError != nil {
			return nil, p.actionError
		}
		return protocolValue(map[string]any{"phase": p.actionPhase, "reason": "not actionable"}), nil
	case strings.Contains(declaration, "function(){return this.location.href}"):
		return protocolValue("https://example.test/form"), nil
	case strings.Contains(declaration, "return rootPath"):
		return protocolObject("root-1"), nil
	}
	return nil, errors.New("unexpected protocol function")
}

func (p *inputFactsPage) FrameDocument(context.Context, string, string) (webview.FrameDocument, error) {
	return webview.FrameDocument{}, errors.New("frames unavailable")
}

func (p *inputFactsPage) Close() error { return nil }

type agentWebFixture struct {
	server    *Server
	manager   *webview.Manager
	device    contracts.Device
	contextID string
	captureID string
}

func setupAgentWebInput(t *testing.T, page *inputFactsPage) agentWebFixture {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := inputFactsWorkspace(t, db)
	evidenceStore, err := evidence.New(db)
	if err != nil {
		t.Fatalf("open evidence store: %v", err)
	}
	device := contracts.Device{DeviceID: "device_input_facts", Platform: "android", Kind: "simulator", PlatformIdentityRef: "android:emulator-input-facts", Epoch: "epoch-test"}
	provider := &inputFactsProvider{device: device}
	auth := prepareInputFactsAuthority(t, provider)
	manager := webview.New(evidenceStore, map[string]webview.Adapter{"android": &inputFactsAdapter{browser: &inputFactsBrowser{page: page}}})
	orch := orchestrator.New(db, auth, evidenceStore, nil, nil)
	orch.WebViews = manager
	server := &Server{Store: db, Authority: auth, Orchestrator: orch}

	scope := webview.Scope{WorkspaceID: workspace, HoldID: "manual-web", OwnerID: "manual-web", OwnerScope: "manual", App: "dev.example.app"}
	anchor := webview.NativeAnchor{AnchorID: "manual-web", WorkspaceID: workspace, HoldID: "manual-web", OwnerID: "manual-web", DeviceID: device.DeviceID, Epoch: device.Epoch, SessionID: "session-test", AppContext: "dev.example.app"}
	binding, err := manager.BindCurrent(context.Background(), scope, contracts.Device{
		DeviceID: device.DeviceID, Platform: "android", Epoch: device.Epoch, SessionID: "session-test",
	}, anchor, contracts.WebBindRequest{TargetID: "target-1", URL: "https://example.test/form"})
	if err != nil {
		t.Fatalf("bind test page: %v", err)
	}
	inspection, err := manager.Inspect(context.Background(), scope, contracts.Device{
		DeviceID: device.DeviceID, Platform: "android", Epoch: device.Epoch, SessionID: "session-test",
	}, anchor, contracts.WebInspectRequest{ContextID: binding.ContextID, Selector: contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: "#ok"}}}})
	if err != nil {
		t.Fatalf("inspect test target: %v", err)
	}
	return agentWebFixture{
		server: server, manager: manager,
		device:    contracts.Device{DeviceID: device.DeviceID, Platform: "android", Epoch: device.Epoch, SessionID: "session-test"},
		contextID: binding.ContextID, captureID: inspection.CaptureID,
	}
}

func (f agentWebFixture) inputParams() map[string]any {
	return map[string]any{
		"contextId": f.contextID,
		"captureId": f.captureID,
		"selector":  map[string]any{"steps": []map[string]any{{"kind": "css", "value": "#ok"}}},
	}
}

func TestAgentWebInputReturnsStructuredSuccessFacts(t *testing.T) {
	page := &inputFactsPage{actionPhase: "completed"}
	fixture := setupAgentWebInput(t, page)
	result, err := fixture.server.agentWeb(context.Background(), "workspace_input_facts", "manual-web", fixture.device.DeviceID, "dev.example.app", "web.click", fixture.inputParams())
	if err != nil {
		t.Fatalf("web.click returned error: %v", err)
	}
	object, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("web.click result = %#v, want object", result)
	}
	for key, want := range map[string]any{
		"ok": true, "outcome": "applied", "status": "completed", "partial": false, "sent": true, "code": "",
	} {
		if object[key] != want {
			t.Fatalf("result[%q] = %#v, want %#v; result=%#v", key, object[key], want, object)
		}
	}
	if _, ok := object["input"].(contracts.NativeInput); !ok {
		t.Fatalf("input record was not returned: %#v", object)
	}
}

func TestAgentWebInputRejectedBeforeEffectCarriesFacts(t *testing.T) {
	page := &inputFactsPage{actionPhase: "rejected"}
	fixture := setupAgentWebInput(t, page)
	_, err := fixture.server.agentWeb(context.Background(), "workspace_input_facts", "manual-web", fixture.device.DeviceID, "dev.example.app", "web.click", fixture.inputParams())
	if err == nil {
		t.Fatal("rejected web input must remain an error")
	}
	var outcome webInputOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("error %T does not carry structured web input facts: %v", err, err)
	}
	data, ok := outcome.OutcomeData().(map[string]any)
	if !ok {
		t.Fatalf("outcome data = %#v, want map", outcome.OutcomeData())
	}
	for key, want := range map[string]any{
		"outcome": "rejected_before_effect", "status": "rejected", "partial": false, "sent": true, "code": "INPUT_REJECTED",
	} {
		if data[key] != want {
			t.Fatalf("error data[%q] = %#v, want %#v; data=%#v", key, data[key], want, data)
		}
	}
	if _, ok := data["input"].(contracts.NativeInput); !ok {
		t.Fatalf("input settlement record was not preserved: %#v", data)
	}
}

func TestAgentWebInputSentFailureIsUnknown(t *testing.T) {
	page := &inputFactsPage{actionError: &webview.DispatchError{Sent: true, Code: "WEBVIEW_ACTION_RESULT_UNAVAILABLE", Cause: errors.New("missing result")}}
	fixture := setupAgentWebInput(t, page)
	_, err := fixture.server.agentWeb(context.Background(), "workspace_input_facts", "manual-web", fixture.device.DeviceID, "dev.example.app", "web.click", fixture.inputParams())
	if err == nil {
		t.Fatal("sent indeterminate web input must remain an error")
	}
	var outcome webInputOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("error %T does not carry structured web input facts: %v", err, err)
	}
	data, ok := outcome.OutcomeData().(map[string]any)
	if !ok {
		t.Fatalf("outcome data = %#v, want map", outcome.OutcomeData())
	}
	if data["outcome"] != "unknown" || data["sent"] != true || data["partial"] != false {
		t.Fatalf("sent failure facts = %#v", data)
	}
	if data["code"] != "WEBVIEW_ACTION_RESULT_UNAVAILABLE" {
		t.Fatalf("code = %#v, want exact dispatch code", data["code"])
	}
}

func TestAgentWebInputFactsCoverPartialAndUnsentOutcomes(t *testing.T) {
	partialReceipt := contracts.Receipt{Outcome: "native_settled_ok", Partial: true}
	outcome, status := webInputOutcome(partialReceipt, true, true)
	if outcome != "unknown" || status != "interrupted" {
		t.Fatalf("partial receipt outcome = %q/%q, want unknown/interrupted", outcome, status)
	}
	outcome, status = webInputOutcome(contracts.Receipt{}, false, false)
	if outcome != "rejected_before_effect" || status != "" {
		t.Fatalf("unsent outcome = %q/%q, want rejected_before_effect with no executor status", outcome, status)
	}
	if settlement := webSettlement(outcome, false); settlement != "not_sent" {
		t.Fatalf("unsent settlement = %q, want not_sent", settlement)
	}
}
