package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func scopeTestService(t *testing.T, resolver DataScopeResolver) *Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	service := &Service{Store: db, Activities: &Activities{}, ResolveDataScope: resolver}
	finish := func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		return encodeAction(t, map[string]any{
			"type": "done", "text": "finished",
			"result": map[string]any{"summary": "done"},
		}), nil
	}
	service.Decide = finish
	service.Generate = finish
	return service
}

func resettableResolver(fingerprint string) DataScopeResolver {
	return func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeResettableTest, Fingerprint: fingerprint}, nil
	}
}

func nativeScopeSession(t *testing.T) Session {
	t.Helper()
	call := ToolCall{ID: "call-observe-1", Method: "device.observe", Params: encode(map[string]any{"deviceId": "dev-1"})}
	object := liveObservationResult("dev.vilox.fixture")
	screen := compactScreen(call, object)
	if screen == nil {
		t.Fatal("fixture screen did not compact")
	}
	return Session{
		ID:          store.ID("agent"),
		WorkspaceID: "ws-scope",
		Target:      Target{WorkspaceID: "ws-scope", DeviceID: "dev-1", App: "dev.vilox.fixture", AppID: "fixture"},
		Status:      StatusPlanning,
		Turn:        1,
		StepBudget:  24,
		Screen:      screen,
	}
}

func tapReply(t *testing.T) Action {
	t.Helper()
	return Action{Type: ActionTool, Method: "device.act", Params: rawParams(t, map[string]any{"action": "tap", "nodeRef": 2})}
}

type nativeDispatchRecord struct {
	observations int
	actions      int
	actionParams []map[string]any
}

func installNativeDispatch(service *Service, record *nativeDispatchRecord) {
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		switch method {
		case "device.observe":
			record.observations++
			return liveObservationResult("dev.vilox.fixture"), nil
		case "device.act":
			record.actions++
			record.actionParams = append(record.actionParams, copyDispatchParams(params))
			return map[string]any{"ok": true}, nil
		default:
			return nil, errors.New("unexpected dispatch " + method)
		}
	}
}

func webScopeSession(t *testing.T) Session {
	t.Helper()
	session := nativeScopeSession(t)
	session.Screen = nil
	session.WebOwner = "owner-x"
	session.Web = &webScreen{
		Title:         "Checkout",
		ObservationID: "web-obs-1",
		Binding: contracts.WebBinding{
			ContextID:  "ctx-1",
			DeviceID:   "dev-1",
			App:        "dev.vilox.fixture",
			TargetID:   "target-1",
			URL:        "http://127.0.0.1:8787/checkout?token=secret",
			DocumentID: "doc-1",
			RootPath:   []contracts.WebRoot{},
		},
		Nodes: []webNode{
			{Ref: 1, ID: "title", Tag: "h1", Text: "Checkout", Visible: true, Enabled: true},
			{Ref: 2, ID: "pay", Tag: "button", Text: "Pay", Visible: true, Enabled: true},
			{Ref: 3, ID: "name", Tag: "input", Visible: true, Enabled: true, Editable: true},
		},
	}
	return session
}

type webDispatchRecord struct {
	inputs     int
	operations []string
}

func installWebDispatch(service *Service, record *webDispatchRecord) {
	service.WebPort = func(ctx context.Context, workspace, deviceID, app string) (int, error) {
		return 0, errors.New("unexpected WebPort call")
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		return nil, errors.New("unexpected dispatch " + method)
	}
	service.WebCall = func(ctx context.Context, workspace, owner, deviceID, app, method string, params map[string]any) (any, error) {
		record.operations = append(record.operations, method)
		switch method {
		case "web.inspect":
			var selector contracts.WebSelector
			_ = contracts.DecodeJSON(encode(params["selector"]), &selector)
			if len(selector.Steps) == 1 && strings.HasPrefix(selector.Steps[0].Value, "#") && !strings.Contains(selector.Steps[0].Value, ":") {
				return contracts.WebInspection{
					Binding: contracts.WebBinding{
						ContextID: "ctx-1", DeviceID: "dev-1", App: "dev.vilox.fixture", TargetID: "target-1",
						URL: "http://127.0.0.1:8787/checkout?token=secret", DocumentID: "doc-1", RootPath: []contracts.WebRoot{},
					},
					CaptureID: "cap-1",
					Complete:  true,
					Total:     1,
					Elements: []contracts.WebElement{{
						NodeID: "n2", Tag: "button", ID: "pay", Text: "Pay", TextComplete: true,
						Enabled: true, Visible: true,
					}},
				}, nil
			}
			return contracts.WebInspection{
				Binding: contracts.WebBinding{
					ContextID: "ctx-1", DeviceID: "dev-1", App: "dev.vilox.fixture", TargetID: "target-1",
					URL: "http://127.0.0.1:8787/checkout?token=secret", DocumentID: "doc-1", RootPath: []contracts.WebRoot{},
				},
				CaptureID: "cap-all",
				Complete:  true,
				Total:     3,
				Elements: []contracts.WebElement{
					{NodeID: "n1", Tag: "h1", ID: "title", Text: "Checkout", TextComplete: true, Enabled: true, Visible: true},
					{NodeID: "n2", Tag: "button", ID: "pay", Text: "Pay", TextComplete: true, Enabled: true, Visible: true},
					{NodeID: "n3", Tag: "input", ID: "name", TextComplete: true, Enabled: true, Visible: true, Editable: true, ValueAvailable: true, Value: stringPtr("")},
				},
			}, nil
		case "web.click", "web.fill":
			record.inputs++
			return map[string]any{"ok": true}, nil
		case "web.targets":
			return []contracts.WebTarget{{TargetID: "target-1", App: "dev.vilox.fixture", URL: "http://127.0.0.1:8787/checkout?token=secret", Title: "Checkout"}}, nil
		case "web.bind":
			return contracts.WebBinding{
				ContextID: "ctx-1", DeviceID: "dev-1", App: "dev.vilox.fixture", TargetID: "target-1",
				URL: "http://127.0.0.1:8787/checkout?token=secret", DocumentID: "doc-1", RootPath: []contracts.WebRoot{},
			}, nil
		}
		return nil, errors.New("unexpected web operation " + method)
	}
}

func stringPtr(value string) *string {
	return &value
}

func TestAppActionPrimitiveClassification(t *testing.T) {
	cases := []struct {
		name      string
		method    string
		params    map[string]any
		primitive string
		gated     bool
	}{
		{name: "device tap is gated", method: "device.act", params: map[string]any{"action": "tap"}, primitive: "tap", gated: true},
		{name: "device long press is gated", method: "device.act", params: map[string]any{"action": "longPress"}, primitive: "longPress", gated: true},
		{name: "device type is gated", method: "device.act", params: map[string]any{"action": "type"}, primitive: "type", gated: true},
		{name: "device key is gated", method: "device.act", params: map[string]any{"action": "key"}, primitive: "key", gated: true},
		{name: "device back is gated", method: "device.act", params: map[string]any{"action": "back"}, primitive: "back", gated: true},
		{name: "device home is gated", method: "device.act", params: map[string]any{"action": "home"}, primitive: "home", gated: true},
		{name: "empty device action fails closed", method: "device.act", params: map[string]any{}, primitive: "act", gated: true},
		{name: "device scroll is direct", method: "device.act", params: map[string]any{"action": "scroll"}, primitive: "scroll", gated: false},
		{name: "web click is gated", method: "web.click", params: map[string]any{}, primitive: "web.click", gated: true},
		{name: "web fill is gated", method: "web.fill", params: map[string]any{}, primitive: "web.fill", gated: true},
		{name: "web scroll is direct", method: "web.scroll", params: map[string]any{}, primitive: "", gated: false},
		{name: "device observe is direct", method: "device.observe", params: map[string]any{}, primitive: "", gated: false},
		{name: "web observe is direct", method: "web.observe", params: map[string]any{}, primitive: "", gated: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primitive, gated := appActionPrimitive(tc.method, tc.params)
			if primitive != tc.primitive || gated != tc.gated {
				t.Fatalf("appActionPrimitive(%q) = %q/%v, want %q/%v", tc.method, primitive, gated, tc.primitive, tc.gated)
			}
		})
	}
}

func TestResettableScopeDispatchesDirectly(t *testing.T) {
	service := scopeTestService(t, resettableResolver("fp-1"))
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err != nil {
		t.Fatalf("performTool: %v", err)
	}
	if record.actions != 1 {
		t.Fatalf("device.act dispatches = %d, want exactly one direct dispatch", record.actions)
	}
	if got.Pending != nil {
		t.Fatalf("resettable scope must not create an approval: %#v", got.Pending)
	}
	if got.Status != StatusDone {
		t.Fatalf("session status = %q, want done", got.Status)
	}
	var actionCall *ToolCall
	for index := range got.Calls {
		if got.Calls[index].Method == "device.act" {
			actionCall = &got.Calls[index]
		}
	}
	if actionCall == nil {
		t.Fatalf("no device.act tool call recorded: %#v", got.Calls)
	}
	if actionCall.Scope != ScopeResettableTest {
		t.Fatalf("dispatched call dataScope = %q, want %q", actionCall.Scope, ScopeResettableTest)
	}
	if actionCall.Approval != "" {
		t.Fatalf("direct dispatch must not carry an approval id: %q", actionCall.Approval)
	}
}

func TestUnclassifiedScopeStopsBeforeDispatch(t *testing.T) {
	var resolved []ScopeRequest
	resolver := func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		resolved = append(resolved, req)
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	}
	service := scopeTestService(t, resolver)
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err != nil {
		t.Fatalf("performTool: %v", err)
	}
	if record.actions != 0 {
		t.Fatalf("unclassified tap dispatched %d times before approval", record.actions)
	}
	if got.Status != StatusWaitingUser || got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
		t.Fatalf("session = %q pending %#v, want waiting_user with app_action approval", got.Status, got.Pending)
	}
	if len(resolved) != 1 {
		t.Fatalf("resolver calls = %d, want 1", len(resolved))
	}
	req := resolved[0]
	if req.Method != "device.act" || req.Primitive != "tap" || req.Package != "dev.vilox.fixture" || req.ForegroundPackage != "dev.vilox.fixture" {
		t.Fatalf("scope request facts = %#v", req)
	}
	preview := got.Pending.Data["preview"].(map[string]any)
	if preview["scope"] != ScopeUnclassified || preview["reason"] != scopeReasonUnclassified {
		t.Fatalf("preview scope = %#v", preview)
	}
	if preview["deviceId"] != "dev-1" || preview["package"] != "dev.vilox.fixture" {
		t.Fatalf("preview device/app = %#v", preview)
	}
	surface := preview["surface"].(map[string]any)
	if surface["kind"] != "native" || surface["appId"] != "dev.vilox.fixture" {
		t.Fatalf("preview surface = %#v", surface)
	}
	target := preview["target"].(map[string]any)
	if target["id"] != "open" || target["text"] != "Open" {
		t.Fatalf("preview target = %#v", target)
	}
	if selector, _ := target["selector"].(map[string]any); selector["id"] != "open" {
		t.Fatalf("preview target selector = %#v", target["selector"])
	}
	impact := stringValue(preview["impact"])
	if !strings.Contains(impact, "点击") || !strings.Contains(impact, "不能确认其可撤销") || !strings.Contains(impact, "未做业务语义判断") {
		t.Fatalf("preview impact = %q", impact)
	}
	if got.Pending.Reason != impact {
		t.Fatalf("approval reason = %q, want the impact text", got.Pending.Reason)
	}
}

func TestMissingOrFailingResolverFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resolver DataScopeResolver
	}{
		{name: "nil resolver"},
		{name: "resolver error", resolver: func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
			return ScopeResolution{}, errors.New("WORKSPACE_GONE")
		}},
		{name: "unknown verdict", resolver: func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
			return ScopeResolution{Scope: "trusted"}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := scopeTestService(t, tc.resolver)
			service.ResolveDataScope = tc.resolver
			record := &nativeDispatchRecord{}
			installNativeDispatch(service, record)
			session := nativeScopeSession(t)
			got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
			if err != nil {
				t.Fatalf("performTool: %v", err)
			}
			if record.actions != 0 {
				t.Fatalf("fail-closed path dispatched %d times", record.actions)
			}
			if got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
				t.Fatalf("pending = %#v, want app_action approval", got.Pending)
			}
			preview := got.Pending.Data["preview"].(map[string]any)
			if preview["scope"] != ScopeUnclassified {
				t.Fatalf("fail-closed scope = %#v", preview["scope"])
			}
		})
	}
}

func TestNativeScrollStaysDirectWithoutScope(t *testing.T) {
	service := scopeTestService(t, nil)
	scrolls := 0
	mutations := 0
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		switch method {
		case "device.observe":
			return scrollFixtureResult(), nil
		case "device.act":
			if stringValue(params["action"]) == "scroll" {
				scrolls++
			} else {
				mutations++
			}
			return map[string]any{"ok": true}, nil
		default:
			return nil, errors.New("unexpected dispatch " + method)
		}
	}
	call := ToolCall{ID: "call-scroll-observe", Method: "device.observe", Params: encode(map[string]any{"deviceId": "dev-1"})}
	object := scrollFixtureResult()
	screen := compactScreen(call, object)
	if screen == nil {
		t.Fatal("scroll fixture did not compact")
	}
	session := Session{
		ID:          store.ID("agent"),
		WorkspaceID: "ws-scope",
		Target:      Target{WorkspaceID: "ws-scope", DeviceID: "dev-1", App: "dev.vilox.fixture", AppID: "fixture"},
		Status:      StatusPlanning,
		Turn:        1,
		StepBudget:  24,
		Screen:      screen,
	}
	reply := Action{Type: ActionTool, Method: "device.act", Params: rawParams(t, map[string]any{"action": "scroll", "nodeRef": 2, "direction": "up"})}
	got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
	if err != nil {
		t.Fatalf("performTool scroll: %v", err)
	}
	if got.Pending != nil {
		t.Fatalf("scroll created an approval without any resolver: %#v", got.Pending)
	}
	if mutations != 0 {
		t.Fatalf("scroll triggered a mutating dispatch: %d", mutations)
	}
	if scrolls != 1 {
		t.Fatalf("scroll dispatches = %d, want 1 direct scroll without scope resolution", scrolls)
	}
}

func scrollFixtureResult() map[string]any {
	return map[string]any{
		"source": "live",
		"stale":  false,
		"appId":  "dev.vilox.fixture",
		"tree": []any{
			map[string]any{"id": "screen", "text": "Screen", "enabled": true},
			map[string]any{"id": "list", "enabled": true, "scrollable": true},
		},
	}
}

func TestApprovalInputPreviewRedaction(t *testing.T) {
	resolver := func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	}
	cases := []struct {
		name         string
		text         string
		wantRedacted bool
		wantPreview  bool
	}{
		{name: "ordinary text shows a bounded preview", text: " Vilox fixture user ", wantPreview: true},
		{name: "sensitive marked text is redacted", text: "first " + redactedValue + " last", wantRedacted: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := scopeTestService(t, resolver)
			installNativeDispatch(service, &nativeDispatchRecord{})
			session := nativeScopeSession(t)
			session.Screen.Nodes[1].Editable = true
			session.Screen.Nodes[1].InputProtection = "public"
			reply := Action{Type: ActionTool, Method: "device.act", Params: rawParams(t, map[string]any{
				"action": "type", "nodeRef": 2, "text": tc.text,
			})}
			got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
			if err != nil {
				t.Fatalf("performTool type: %v", err)
			}
			if got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
				t.Fatalf("pending = %#v, want app_action approval", got.Pending)
			}
			preview := got.Pending.Data["preview"].(map[string]any)
			input, ok := preview["input"].(map[string]any)
			if !ok {
				t.Fatalf("preview missing input summary: %#v", preview)
			}
			if input["redacted"] == true != tc.wantRedacted {
				t.Fatalf("input redacted = %#v, want %v", input["redacted"], tc.wantRedacted)
			}
			if tc.wantRedacted {
				if _, exists := input["preview"]; exists {
					t.Fatalf("redacted input leaked a preview: %#v", input)
				}
				if input["length"] != len([]rune(tc.text)) {
					t.Fatalf("redacted input length = %#v, want %d", input["length"], len([]rune(tc.text)))
				}
			} else {
				previewText := stringValue(input["preview"])
				if previewText == "" || strings.Contains(previewText, tc.text) && len([]rune(tc.text)) > 80 {
					t.Fatalf("bounded preview invalid: %q", previewText)
				}
			}
			if strings.Contains(string(got.Pending.Data["preview"].(map[string]any)["impact"].(string)), tc.text) {
				t.Fatalf("impact text contains the raw input")
			}
		})
	}
}

func approveSession(t *testing.T, service *Service, session Session, approvalID string, approved bool) (Session, error) {
	t.Helper()
	return service.Approve(context.Background(), session.WorkspaceID, map[string]any{
		"sessionId": session.ID, "approvalId": approvalID, "approved": approved,
	})
}

func createUnclassifiedApproval(t *testing.T, service *Service) (Session, Approval) {
	t.Helper()
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err != nil {
		t.Fatalf("performTool: %v", err)
	}
	if got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
		t.Fatalf("pending = %#v, want app_action approval", got.Pending)
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload stored session: %v", err)
	}
	if stored.Pending == nil || stored.Pending.Internal == nil {
		t.Fatalf("stored pending lost internal scope facts: %#v", stored.Pending)
	}
	if len(stored.Pending.Params) == 0 {
		t.Fatal("stored pending lost the exact dispatch params")
	}
	return stored, *stored.Pending
}

func TestApproveDispatchesExactlyOnce(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	stored, pending := createUnclassifiedApproval(t, service)

	got, err := approveSession(t, service, stored, pending.ID, true)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if record.actions != 1 {
		t.Fatalf("device.act dispatches after approval = %d, want exactly 1", record.actions)
	}
	var actionCall *ToolCall
	for index := range got.Calls {
		if got.Calls[index].Method == "device.act" {
			actionCall = &got.Calls[index]
		}
	}
	if actionCall == nil {
		t.Fatalf("no device.act call in %#v", got.Calls)
	}
	if actionCall.Approval != pending.ID {
		t.Fatalf("call approvalId = %q, want %q", actionCall.Approval, pending.ID)
	}
	if actionCall.Scope != ScopeUnclassified {
		t.Fatalf("call dataScope = %q, want %q", actionCall.Scope, ScopeUnclassified)
	}

	if _, err := approveSession(t, service, stored, pending.ID, true); err == nil || err.Error() != "AGENT_APPROVAL_NOT_PENDING" {
		t.Fatalf("second approval error = %v, want AGENT_APPROVAL_NOT_PENDING", err)
	}
	if record.actions != 1 {
		t.Fatalf("device.act dispatches after repeated approval = %d, want still 1", record.actions)
	}
}

func TestDeniedApprovalDispatchesNothing(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	stored, pending := createUnclassifiedApproval(t, service)

	got, err := approveSession(t, service, stored, pending.ID, false)
	if err != nil {
		t.Fatalf("deny Approve: %v", err)
	}
	if record.actions != 0 {
		t.Fatalf("denied approval dispatched %d times", record.actions)
	}
	if got.Status != StatusFailed || got.Error != "AGENT_APPROVAL_DENIED" {
		t.Fatalf("session = %q/%q, want failed/AGENT_APPROVAL_DENIED", got.Status, got.Error)
	}
	if got.Pending != nil {
		t.Fatalf("denied approval left pending state: %#v", got.Pending)
	}
}

func TestApprovalStaleWhenScopeFactsChange(t *testing.T) {
	fingerprint := "fp-1"
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: fingerprint}, nil
	})
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	stored, pending := createUnclassifiedApproval(t, service)

	// The workspace mapping, backend origins or environment digest changed
	// while the card was open: the resolver fingerprint no longer matches.
	fingerprint = "fp-2"
	got, err := approveSession(t, service, stored, pending.ID, true)
	if err == nil || err.Error() != "AGENT_APPROVAL_STALE" {
		t.Fatalf("stale approval error = %v, want AGENT_APPROVAL_STALE", err)
	}
	if record.actions != 0 {
		t.Fatalf("stale approval dispatched %d times", record.actions)
	}
	if got.Status != StatusFailed || got.Error != "AGENT_APPROVAL_STALE" {
		t.Fatalf("session = %q/%q, want failed/AGENT_APPROVAL_STALE", got.Status, got.Error)
	}
}

func TestApprovalStaleWhenVerdictChanges(t *testing.T) {
	scope := ScopeUnclassified
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: scope, Fingerprint: "fp-1"}, nil
	})
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	stored, pending := createUnclassifiedApproval(t, service)

	scope = ScopeResettableTest
	if _, err := approveSession(t, service, stored, pending.ID, true); err == nil || err.Error() != "AGENT_APPROVAL_STALE" {
		t.Fatalf("verdict flip error = %v, want AGENT_APPROVAL_STALE", err)
	}
	if record.actions != 0 {
		t.Fatalf("verdict flip dispatched %d times", record.actions)
	}
}

func TestPublicProjectionStripsInternalParams(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	installNativeDispatch(service, &nativeDispatchRecord{})
	stored, pending := createUnclassifiedApproval(t, service)

	got, err := service.Get(context.Background(), stored.WorkspaceID, map[string]any{"sessionId": stored.ID})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Pending == nil {
		t.Fatal("public session lost the pending approval entirely")
	}
	if len(got.Pending.Params) != 0 {
		t.Fatalf("public pending leaked exact params: %s", got.Pending.Params)
	}
	if got.Pending.Internal != nil {
		t.Fatalf("public pending leaked internal scope facts: %#v", got.Pending.Internal)
	}
	if got.Pending.Data["preview"] == nil {
		t.Fatal("public pending lost the structured preview")
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal public session: %v", err)
	}
	if strings.Contains(string(raw), `"nodeRef":2`) && strings.Contains(string(raw), `"internal"`) {
		t.Fatalf("public session JSON contains internal approval state")
	}
	for _, message := range got.Messages {
		if message.Data == nil {
			continue
		}
		if approval, ok := message.Data["approval"].(map[string]any); ok {
			if approval["params"] != nil || approval["internal"] != nil {
				t.Fatalf("message approval leaked params or internal state: %#v", approval)
			}
		}
		if approval, ok := message.Data["approval"].(*Approval); ok && approval != nil {
			if len(approval.Params) != 0 || approval.Internal != nil {
				t.Fatalf("message approval struct leaked internal state: %#v", approval)
			}
		}
	}
	if len(pending.Params) == 0 {
		t.Fatal("internal pending must keep the exact dispatch params")
	}
}

func TestWebApprovalRetainsBindingUntilDecision(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &webDispatchRecord{}
	installWebDispatch(service, record)
	released := 0
	service.ReleaseWeb = func(ctx context.Context, workspace, owner, deviceID string) error {
		released++
		return nil
	}
	session := webScopeSession(t)
	reply := Action{Type: ActionTool, Method: "web.click", Params: rawParams(t, map[string]any{"nodeRef": 2})}
	got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
	if err != nil {
		t.Fatalf("performTool web.click: %v", err)
	}
	if record.inputs != 0 {
		t.Fatalf("unclassified web.click dispatched %d inputs before approval", record.inputs)
	}
	if got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
		t.Fatalf("pending = %#v, want app_action approval", got.Pending)
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload stored session: %v", err)
	}
	if released != 0 {
		t.Fatalf("web binding released %d times while the web approval was pending", released)
	}
	if stored.Web == nil || stored.WebOwner == "" {
		t.Fatalf("web binding dropped while the approval was pending: web=%#v owner=%q", stored.Web, stored.WebOwner)
	}
	preview := stored.Pending.Data["preview"].(map[string]any)
	surface := preview["surface"].(map[string]any)
	if surface["kind"] != "web" || surface["title"] != "Checkout" {
		t.Fatalf("web preview surface = %#v", surface)
	}
	if url := stringValue(surface["url"]); !strings.Contains(url, "token=") || strings.Contains(url, "secret") {
		t.Fatalf("preview url must keep the redacted query shape without values: %q", url)
	}
	target := preview["target"].(map[string]any)
	if target["id"] != "pay" || target["text"] != "Pay" {
		t.Fatalf("web preview target = %#v", target)
	}

	if _, err := approveSession(t, service, stored, stored.Pending.ID, false); err != nil {
		t.Fatalf("deny Approve: %v", err)
	}
	if released != 1 {
		t.Fatalf("web binding released %d times after denial, want exactly 1", released)
	}
	if record.inputs != 0 {
		t.Fatalf("denied web.click dispatched %d inputs", record.inputs)
	}
}

func TestWebApproveDispatchesOnceWithRecheck(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &webDispatchRecord{}
	installWebDispatch(service, record)
	service.ReleaseWeb = func(ctx context.Context, workspace, owner, deviceID string) error {
		return nil
	}
	session := webScopeSession(t)
	reply := Action{Type: ActionTool, Method: "web.click", Params: rawParams(t, map[string]any{"nodeRef": 2})}
	got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
	if err != nil {
		t.Fatalf("performTool web.click: %v", err)
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload stored session: %v", err)
	}
	if _, err := approveSession(t, service, stored, stored.Pending.ID, true); err != nil {
		t.Fatalf("Approve web.click: %v", err)
	}
	if record.inputs != 1 {
		t.Fatalf("web.click inputs after approval = %d, want exactly 1", record.inputs)
	}
	inspectBeforeInput := 0
	for index, operation := range record.operations {
		if operation == "web.click" {
			inspectBeforeInput = index
			break
		}
	}
	seenInspect := false
	for _, operation := range record.operations[:inspectBeforeInput] {
		if operation == "web.inspect" {
			seenInspect = true
		}
	}
	if !seenInspect {
		t.Fatalf("approved web.click dispatched without the exact document re-inspection: %#v", record.operations)
	}
}

func TestWebScopeFactsCarryDocumentAndFrames(t *testing.T) {
	var resolved []ScopeRequest
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		resolved = append(resolved, req)
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	installWebDispatch(service, &webDispatchRecord{})
	service.ReleaseWeb = func(ctx context.Context, workspace, owner, deviceID string) error {
		return nil
	}
	session := webScopeSession(t)
	session.Web.Binding.RootPath = []contracts.WebRoot{
		{Kind: "frame", Selector: "#embed", ExpectedURL: "http://127.0.0.1:8787/frame"},
	}
	session.Web.Nodes[1].FrameURL = "https://third-party.example/pay"
	reply := Action{Type: ActionTool, Method: "web.click", Params: rawParams(t, map[string]any{"nodeRef": 2})}
	if _, err := service.performTool(context.Background(), session, model.DecideCapability, reply); err != nil {
		t.Fatalf("performTool web.click: %v", err)
	}
	if len(resolved) != 1 {
		t.Fatalf("resolver calls = %d, want 1", len(resolved))
	}
	req := resolved[0]
	if req.DocumentURL != "http://127.0.0.1:8787/checkout?token=secret" {
		t.Fatalf("document fact = %q, want the raw binding url", req.DocumentURL)
	}
	frames := strings.Join(req.FrameURLs, ",")
	if !strings.Contains(frames, "http://127.0.0.1:8787/frame") || !strings.Contains(frames, "https://third-party.example/pay") {
		t.Fatalf("frame facts = %#v", req.FrameURLs)
	}
	if req.Primitive != "web.click" {
		t.Fatalf("primitive = %q, want web.click", req.Primitive)
	}
}

// outcomeTestError mimics the production dispatcher errors: the outcome fact
// travels in OutcomeData, never in the prose message.
type outcomeTestError struct {
	outcome string
}

func (e outcomeTestError) Error() string { return "WEB_INPUT_OUTCOME_UNKNOWN: write ended" }
func (e outcomeTestError) OutcomeData() any {
	return map[string]any{"outcome": e.outcome}
}

func TestUnknownOutcomeBlocksSameSessionContinuation(t *testing.T) {
	service := scopeTestService(t, resettableResolver("fp-1"))
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	failing := service.Call
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		if method == "device.act" {
			record.actions++
			return nil, outcomeTestError{outcome: OutcomeUnknown}
		}
		return failing(ctx, workspace, method, params)
	}
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err == nil || !strings.Contains(err.Error(), "WEB_INPUT_OUTCOME_UNKNOWN") {
		t.Fatalf("performTool error = %v, want WEB_INPUT_OUTCOME_UNKNOWN", err)
	}
	if !got.OutcomeBlocked {
		t.Fatal("session did not record the unknown outcome block")
	}
	var actionCall *ToolCall
	for index := range got.Calls {
		if got.Calls[index].Method == "device.act" {
			actionCall = &got.Calls[index]
		}
	}
	if actionCall == nil || actionCall.Outcome != OutcomeUnknown {
		t.Fatalf("action call outcome = %#v, want unknown", actionCall)
	}
	if got.Status != StatusFailed {
		t.Fatalf("session status = %q, want failed", got.Status)
	}

	if _, err := service.Message(context.Background(), got.WorkspaceID, map[string]any{
		"sessionId": got.ID, "text": "继续",
	}); err == nil || err.Error() != "AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED" {
		t.Fatalf("message after unknown outcome error = %v, want AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED", err)
	}
	if _, err := service.Step(context.Background(), got.WorkspaceID, map[string]any{
		"sessionId": got.ID,
	}); err == nil || err.Error() != "AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED" {
		t.Fatalf("step after unknown outcome error = %v, want AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED", err)
	}
	if record.actions != 1 {
		t.Fatalf("device.act dispatched %d times, want exactly 1 with no replay", record.actions)
	}
}

func TestStructuredOutcomeUnknownBlocks(t *testing.T) {
	service := scopeTestService(t, resettableResolver("fp-1"))
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	failing := service.Call
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		if method == "device.act" {
			record.actions++
			return map[string]any{"ok": true, "outcome": "unknown", "code": "TEXT_MUTATION_UNCONFIRMED"}, nil
		}
		return failing(ctx, workspace, method, params)
	}
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err == nil || !strings.Contains(err.Error(), "ACTION_OUTCOME_UNKNOWN") {
		t.Fatalf("performTool error = %v, want ACTION_OUTCOME_UNKNOWN", err)
	}
	if !got.OutcomeBlocked {
		t.Fatal("structured unknown outcome did not block the session")
	}
}

func TestDeterminedOutcomeDoesNotBlock(t *testing.T) {
	for _, outcome := range []string{"applied", "rejected_before_effect"} {
		t.Run(outcome, func(t *testing.T) {
			service := scopeTestService(t, resettableResolver("fp-1"))
			record := &nativeDispatchRecord{}
			installNativeDispatch(service, record)
			passing := service.Call
			service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
				if method == "device.act" {
					record.actions++
					return map[string]any{"ok": true, "outcome": outcome}, nil
				}
				return passing(ctx, workspace, method, params)
			}
			session := nativeScopeSession(t)
			got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
			if err != nil {
				t.Fatalf("performTool: %v", err)
			}
			if got.OutcomeBlocked {
				t.Fatalf("determined outcome %q blocked the session", outcome)
			}
			var actionCall *ToolCall
			for index := range got.Calls {
				if got.Calls[index].Method == "device.act" {
					actionCall = &got.Calls[index]
				}
			}
			if actionCall == nil || actionCall.Outcome != outcome {
				t.Fatalf("action call outcome = %#v, want %q", actionCall, outcome)
			}
		})
	}
}

func TestOrdinaryFailureDoesNotBlockContinuation(t *testing.T) {
	service := scopeTestService(t, resettableResolver("fp-1"))
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	failing := service.Call
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		if method == "device.act" {
			record.actions++
			return nil, errors.New("DEVICE_TARGET_NOT_FOUND")
		}
		return failing(ctx, workspace, method, params)
	}
	session := nativeScopeSession(t)
	got, err := service.performTool(context.Background(), session, model.DecideCapability, tapReply(t))
	if err == nil || err.Error() != "DEVICE_TARGET_NOT_FOUND" {
		t.Fatalf("performTool error = %v, want DEVICE_TARGET_NOT_FOUND", err)
	}
	if got.OutcomeBlocked {
		t.Fatal("a rejected-before-effect style failure must not block continuation")
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.OutcomeBlocked {
		t.Fatal("stored session incorrectly carries the outcome block")
	}
}

func TestInterruptAbandonedBlocksInterruptedMutation(t *testing.T) {
	service := scopeTestService(t, nil)
	db := service.Store
	ctx := context.Background()
	now := store.Now()
	mutating := Session{
		ID: "agent-interrupted-mutation", WorkspaceID: "ws-scope", Status: StatusToolCall,
		Target: Target{WorkspaceID: "ws-scope"}, Turn: 1, CreatedAt: now, UpdatedAt: now,
		Calls: []ToolCall{{
			Turn: 1, ID: "call-running", Method: "device.act",
			Params: encode(map[string]any{"deviceId": "dev-1", "action": "tap"}),
			Status: "running", StartedAt: now,
		}},
	}
	readonly := Session{
		ID: "agent-interrupted-scroll", WorkspaceID: "ws-scope", Status: StatusToolCall,
		Target: Target{WorkspaceID: "ws-scope"}, Turn: 1, CreatedAt: now, UpdatedAt: now,
		Calls: []ToolCall{{
			Turn: 1, ID: "call-scroll", Method: "device.act",
			Params: encode(map[string]any{"deviceId": "dev-1", "action": "scroll"}),
			Status: "running", StartedAt: now,
		}},
	}
	for _, session := range []Session{mutating, readonly} {
		copyValue := session
		copyValue.Revision = 0
		doc := store.Doc{Kind: sessionKind, ID: session.ID, Workspace: session.WorkspaceID, Value: copyValue, CreateOnly: true}
		if err := db.Batch(ctx, []store.Doc{doc}, "", session.ID, nil); err != nil {
			t.Fatalf("seed session %s: %v", session.ID, err)
		}
	}
	if err := InterruptAbandoned(ctx, db); err != nil {
		t.Fatalf("InterruptAbandoned: %v", err)
	}
	blocked, _, err := service.get(ctx, "ws-scope", "agent-interrupted-mutation")
	if err != nil {
		t.Fatalf("reload interrupted mutation session: %v", err)
	}
	if !blocked.OutcomeBlocked {
		t.Fatal("cold start did not block the interrupted mutation session")
	}
	if _, err := service.Message(ctx, "ws-scope", map[string]any{
		"sessionId": blocked.ID, "text": "继续",
	}); err == nil || err.Error() != "AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED" {
		t.Fatalf("message on interrupted mutation error = %v, want AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED", err)
	}
	scroll, _, err := service.get(ctx, "ws-scope", "agent-interrupted-scroll")
	if err != nil {
		t.Fatalf("reload interrupted scroll session: %v", err)
	}
	if scroll.OutcomeBlocked {
		t.Fatal("an interrupted scroll must not block the session")
	}
}

func TestScopeFactsRoundTripThroughStore(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	installNativeDispatch(service, &nativeDispatchRecord{})
	_, pending := createUnclassifiedApproval(t, service)
	req, ok := scopeRequestFromInternal(pending.Internal)
	if !ok {
		t.Fatalf("internal facts did not round trip: %#v", pending.Internal)
	}
	if req.Method != "device.act" || req.Primitive != "tap" || req.Package != "dev.vilox.fixture" {
		t.Fatalf("round-tripped facts = %#v", req)
	}
	if stringValue(pending.Internal[approvalInternalCheck]) == "" {
		t.Fatal("missing scope check hash in internal record")
	}
}

func TestApproveRevalidatesWithFrozenFacts(t *testing.T) {
	var resolved []ScopeRequest
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		resolved = append(resolved, req)
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &nativeDispatchRecord{}
	installNativeDispatch(service, record)
	stored, pending := createUnclassifiedApproval(t, service)

	if _, err := approveSession(t, service, stored, pending.ID, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("resolver calls = %d, want one at creation and one at approval", len(resolved))
	}
	creation, err := json.Marshal(resolved[0])
	if err != nil {
		t.Fatalf("marshal creation facts: %v", err)
	}
	approval, err := json.Marshal(resolved[1])
	if err != nil {
		t.Fatalf("marshal approval facts: %v", err)
	}
	if string(creation) != string(approval) {
		t.Fatalf("approval re-resolution used different facts:\ncreation %s\napproval %s", creation, approval)
	}
	if resolved[1].ForegroundPackage != "dev.vilox.fixture" {
		t.Fatalf("frozen foreground fact = %q", resolved[1].ForegroundPackage)
	}
}

func TestWebFillInputSummaryRedacted(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	installWebDispatch(service, &webDispatchRecord{})
	service.ReleaseWeb = func(ctx context.Context, workspace, owner, deviceID string) error {
		return nil
	}
	session := webScopeSession(t)
	reply := Action{Type: ActionTool, Method: "web.fill", Params: rawParams(t, map[string]any{
		"nodeRef": 3, "text": "first " + redactedValue + " last",
	})}
	got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
	if err != nil {
		t.Fatalf("performTool web.fill: %v", err)
	}
	if got.Pending == nil || got.Pending.Kind != ApprovalAppAction {
		t.Fatalf("pending = %#v, want app_action approval", got.Pending)
	}
	preview := got.Pending.Data["preview"].(map[string]any)
	input, ok := preview["input"].(map[string]any)
	if !ok {
		t.Fatalf("web.fill preview missing input summary: %#v", preview)
	}
	if input["redacted"] != true {
		t.Fatalf("sensitive fill input not redacted: %#v", input)
	}
	if _, exists := input["preview"]; exists {
		t.Fatalf("redacted fill leaked a preview: %#v", input)
	}
	serialized, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal public session: %v", err)
	}
	if strings.Contains(string(serialized), "first ") {
		t.Fatalf("public session leaked the fill input value")
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !strings.Contains(string(stored.Pending.Params), redactedValue) {
		t.Fatal("internal pending lost the exact fill params needed for dispatch")
	}
}

func TestMessageAbandonsWebApprovalAndReleasesBinding(t *testing.T) {
	service := scopeTestService(t, func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeUnclassified, Fingerprint: "fp-1"}, nil
	})
	record := &webDispatchRecord{}
	installWebDispatch(service, record)
	released := 0
	service.ReleaseWeb = func(ctx context.Context, workspace, owner, deviceID string) error {
		released++
		return nil
	}
	session := webScopeSession(t)
	reply := Action{Type: ActionTool, Method: "web.click", Params: rawParams(t, map[string]any{"nodeRef": 2})}
	got, err := service.performTool(context.Background(), session, model.DecideCapability, reply)
	if err != nil {
		t.Fatalf("performTool web.click: %v", err)
	}
	stored, _, err := service.get(context.Background(), got.WorkspaceID, got.ID)
	if err != nil {
		t.Fatalf("reload stored session: %v", err)
	}
	pendingID := stored.Pending.ID
	if _, err := service.Message(context.Background(), stored.WorkspaceID, map[string]any{
		"sessionId": stored.ID, "text": "别点了,换个任务",
	}); err != nil {
		t.Fatalf("Message: %v", err)
	}
	if record.inputs != 0 {
		t.Fatalf("abandoned web.click dispatched %d inputs", record.inputs)
	}
	if released != 1 {
		t.Fatalf("web binding released %d times on abandonment, want exactly 1", released)
	}
	after, _, err := service.get(context.Background(), stored.WorkspaceID, stored.ID)
	if err != nil {
		t.Fatalf("reload after message: %v", err)
	}
	if after.Pending != nil {
		t.Fatalf("message left the abandoned approval pending: %#v", after.Pending)
	}
	if after.Web != nil || after.WebOwner != "" {
		t.Fatalf("message kept the abandoned web binding: web=%#v owner=%q", after.Web, after.WebOwner)
	}
	if _, err := approveSession(t, service, after, pendingID, true); err == nil {
		t.Fatal("the abandoned approval must never dispatch")
	}
	if record.inputs != 0 {
		t.Fatalf("abandoned approval dispatched %d inputs after its id was reused", record.inputs)
	}
}
