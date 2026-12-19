package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	return &Service{Store: db, Activities: &Activities{}}
}

func rawParams(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return raw
}

func TestValidateTargetLabInstallStaysInSessionWorkspace(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		target  Target
		params  map[string]any
		wantErr string
	}{
		{
			name:    "session workspace is required",
			method:  "lab.install",
			target:  Target{},
			params:  map[string]any{"platforms": []string{"android"}},
			wantErr: "AGENT_TARGET_WORKSPACE_REQUIRED",
		},
		{
			name:    "other workspace is denied",
			method:  "lab.install",
			target:  Target{WorkspaceID: "ws-lab"},
			params:  map[string]any{"platforms": []string{"android"}, "workspaceId": "ws-other"},
			wantErr: "AGENT_WORKSPACE_SWITCH_DENIED",
		},
		{
			name:   "omitted workspace uses session workspace",
			method: "lab.install",
			target: Target{WorkspaceID: "ws-lab"},
			params: map[string]any{"platforms": []string{"android"}},
		},
		{
			name:   "same workspace is allowed",
			method: "lab.install",
			target: Target{WorkspaceID: "ws-lab"},
			params: map[string]any{"platforms": []string{"android"}, "workspaceId": "ws-lab"},
		},
		{
			name:    "project session cannot switch to another workspace",
			method:  "task.plan",
			target:  Target{WorkspaceID: "ws-project"},
			params:  map[string]any{"text": "plan", "workspaceId": "ws-lab"},
			wantErr: "AGENT_WORKSPACE_SWITCH_DENIED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTarget(tc.method, tc.target, rawParams(t, tc.params))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateTarget error = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("ValidateTarget error = %v, want %s", err, tc.wantErr)
			}
		})
	}
}

func TestLabInstallDispatchUsesFixedProjectWorkspace(t *testing.T) {
	service := newTestService(t)
	var (
		calls        int
		gotWorkspace string
		gotMethod    string
		gotParams    map[string]any
	)
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		calls++
		gotWorkspace, gotMethod, gotParams = workspace, method, params
		return nil, errors.New("LAB_WORKSPACE_NOT_MANAGED")
	}
	session := Session{
		ID:          "agent_lab_target",
		WorkspaceID: "ws-project",
		Target:      Target{WorkspaceID: "ws-project"},
		Status:      StatusPlanning,
		Turn:        1,
	}
	reply := Action{
		Type:   ActionTool,
		Method: "lab.install",
		Params: rawParams(t, map[string]any{"platforms": []string{"android"}}),
	}
	session, err := service.performTool(context.Background(), session, model.GenerateCapability, reply)
	if err != nil {
		t.Fatalf("performTool: %v", err)
	}
	if calls != 0 {
		t.Fatalf("lab.install dispatched before approval: %d calls", calls)
	}
	if session.Pending == nil || session.Pending.Method != "lab.install" {
		t.Fatalf("expected lab.install approval, got %#v", session.Pending)
	}
	approvedParams := decode(session.Pending.Params)
	if _, present := approvedParams["workspaceId"]; present {
		t.Fatalf("agent rewritten workspaceId: %#v", approvedParams)
	}

	pending := *session.Pending
	session.Pending = nil
	session, err = service.executeApproved(context.Background(), session, pending)
	if err == nil || err.Error() != "LAB_WORKSPACE_NOT_MANAGED" {
		t.Fatalf("executeApproved error = %v, want LAB_WORKSPACE_NOT_MANAGED", err)
	}
	if calls != 1 || gotWorkspace != "ws-project" || gotMethod != "lab.install" {
		t.Fatalf("dispatch = %d calls, workspace %q, method %q; want fixed ws-project lab.install", calls, gotWorkspace, gotMethod)
	}
	if _, present := gotParams["workspaceId"]; present {
		t.Fatalf("dispatched lab.install unexpectedly carried workspaceId: %#v", gotParams)
	}
	if session.Status != StatusFailed || session.Error != "LAB_WORKSPACE_NOT_MANAGED" {
		t.Fatalf("session status/error = %q/%q", session.Status, session.Error)
	}
}

func TestLabInstallRejectsOtherWorkspaceBeforeApproval(t *testing.T) {
	service := newTestService(t)
	dispatched := false
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = true
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	session := Session{
		ID:          "agent_lab_switch",
		WorkspaceID: "ws-lab",
		Target:      Target{WorkspaceID: "ws-lab"},
		Status:      StatusPlanning,
		Turn:        1,
	}
	reply := Action{
		Type:   ActionTool,
		Method: "lab.install",
		Params: rawParams(t, map[string]any{
			"platforms":   []string{"android"},
			"workspaceId": "ws-other",
		}),
	}
	got, err := service.performTool(context.Background(), session, model.GenerateCapability, reply)
	if err == nil || err.Error() != "AGENT_WORKSPACE_SWITCH_DENIED" {
		t.Fatalf("performTool error = %v, want AGENT_WORKSPACE_SWITCH_DENIED", err)
	}
	if dispatched || got.Pending != nil {
		t.Fatalf("cross-workspace lab.install dispatched=%v pending=%#v", dispatched, got.Pending)
	}
	if got.Status != StatusFailed || got.Error != "AGENT_WORKSPACE_SWITCH_DENIED" {
		t.Fatalf("session = %q/%q, want failed/AGENT_WORKSPACE_SWITCH_DENIED", got.Status, got.Error)
	}
}

func TestVerifyLabInstallRequiresSessionWorkspace(t *testing.T) {
	service := newTestService(t)
	params := map[string]any{"platforms": []any{"android"}}
	foreign := map[string]any{
		"workspace": map[string]any{
			"workspaceId": "ws-other",
			"exampleCase": "cases/first-run.vilox.ts",
		},
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		t.Fatalf("workspace.list called for foreign install receipt: %s %v", workspace, params)
		return nil, nil
	}
	if err := service.verifyLabInstall(context.Background(), "ws-session", foreign, params); err == nil ||
		err.Error() != "AGENT_SETTING_NOT_CONFIRMED" {
		t.Fatalf("foreign receipt error = %v, want AGENT_SETTING_NOT_CONFIRMED", err)
	}

	var listedWorkspace string
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		listedWorkspace = workspace
		if method != "workspace.list" {
			t.Fatalf("readback method = %q, want workspace.list", method)
		}
		return []any{map[string]any{
			"workspaceId": "ws-session",
			"apps":        map[string]any{"android": "dev.vilox.fixture"},
		}}, nil
	}
	matching := map[string]any{
		"workspace": map[string]any{
			"workspaceId": "ws-session",
			"exampleCase": "cases/first-run.vilox.ts",
		},
	}
	if err := service.verifyLabInstall(context.Background(), "ws-session", matching, params); err != nil {
		t.Fatalf("matching receipt error = %v", err)
	}
	if listedWorkspace != "ws-session" {
		t.Fatalf("workspace.list readback workspace = %q, want ws-session", listedWorkspace)
	}
}

func TestModelCapabilitySelection(t *testing.T) {
	cases := []struct {
		name    string
		session Session
		want    string
	}{
		{name: "normal session starts with generate", want: model.GenerateCapability},
		{name: "live screen hands off to decide", session: Session{Screen: &liveScreen{}}, want: model.DecideCapability},
		{name: "web binding hands off to decide", session: Session{Web: &webScreen{}}, want: model.DecideCapability},
		{name: "live only starts with decide", session: Session{LiveOnly: true}, want: model.DecideCapability},
		{name: "library always stays generate", session: Session{Library: true, Screen: &liveScreen{}}, want: model.GenerateCapability},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.session.modelCapability(); got != tc.want {
				t.Fatalf("modelCapability() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAllowedToolCapabilityMatrix(t *testing.T) {
	planning := Session{}
	deciding := Session{Screen: &liveScreen{}}
	webBoundary := Session{Screen: &liveScreen{WebViewBoundary: true}}
	liveOnly := Session{LiveOnly: true, Screen: &liveScreen{WebViewBoundary: true}}
	library := Session{Library: true}
	cases := []struct {
		name       string
		session    Session
		capability string
		method     string
		want       bool
	}{
		{name: "generate cannot act on device", session: planning, capability: model.GenerateCapability, method: "device.act", want: false},
		{name: "generate cannot launch app", session: planning, capability: model.GenerateCapability, method: "app.launch", want: false},
		{name: "generate cannot start run", session: planning, capability: model.GenerateCapability, method: "run.start", want: false},
		{name: "generate cannot qualify case", session: planning, capability: model.GenerateCapability, method: "case.qualify", want: false},
		{name: "generate cannot clear capture", session: planning, capability: model.GenerateCapability, method: "capture.clear", want: false},
		{name: "generate cannot start task", session: planning, capability: model.GenerateCapability, method: "task.start", want: false},
		{name: "generate cannot open web view", session: planning, capability: model.GenerateCapability, method: "web.observe", want: false},
		{name: "generate cannot use web tools even with boundary", session: webBoundary, capability: model.GenerateCapability, method: "web.observe", want: false},
		{name: "generate can take read only device bridge", session: planning, capability: model.GenerateCapability, method: "device.observe", want: true},
		{name: "generate can plan task", session: planning, capability: model.GenerateCapability, method: "task.plan", want: true},
		{name: "generate can save case", session: planning, capability: model.GenerateCapability, method: "case.save", want: true},
		{name: "generate can plan catalog change", session: planning, capability: model.GenerateCapability, method: "catalog.plan", want: true},
		{name: "generate can install lab in fixed workspace", session: planning, capability: model.GenerateCapability, method: "lab.install", want: true},
		{name: "decide can act on device", session: deciding, capability: model.DecideCapability, method: "device.act", want: true},
		{name: "decide keeps planning tools", session: deciding, capability: model.DecideCapability, method: "task.plan", want: true},
		{name: "decide needs web boundary for web tools", session: deciding, capability: model.DecideCapability, method: "web.observe", want: false},
		{name: "decide with web boundary can observe web", session: webBoundary, capability: model.DecideCapability, method: "web.observe", want: true},
		{name: "live only decide can act", session: liveOnly, capability: model.DecideCapability, method: "device.act", want: true},
		{name: "live only decide cannot save case", session: liveOnly, capability: model.DecideCapability, method: "case.save", want: false},
		{name: "live only generate is denied", session: liveOnly, capability: model.GenerateCapability, method: "device.act", want: false},
		{name: "library can list runs", session: library, capability: model.GenerateCapability, method: "run.list", want: true},
		{name: "library cannot act", session: library, capability: model.GenerateCapability, method: "device.act", want: false},
		{name: "library cannot plan tasks", session: library, capability: model.GenerateCapability, method: "task.plan", want: false},
		{name: "unknown capability fails closed", session: planning, capability: model.VisionCapability, method: "device.observe", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.session.allowedTool(tc.capability, tc.method); got != tc.want {
				t.Fatalf("allowedTool(%q, %q) = %v, want %v", tc.capability, tc.method, got, tc.want)
			}
		})
	}
}

func TestDecideOnlyToolsAreWhitelisted(t *testing.T) {
	for method := range decideOnlyTools {
		if _, ok := toolWhitelist[method]; !ok {
			t.Errorf("decide-only tool %q is not in toolWhitelist", method)
		}
	}
}

func TestGenerateDeviceActionRejectedDeterministically(t *testing.T) {
	service := newTestService(t)
	dispatched := false
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = true
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	session := Session{
		ID:          "agent_policy_error",
		WorkspaceID: "ws-policy",
		Target:      Target{WorkspaceID: "ws-policy"},
		Status:      StatusPlanning,
		Turn:        1,
	}
	reply := Action{
		Type:   ActionTool,
		Method: "device.act",
		Params: rawParams(t, map[string]any{"deviceId": "dev-1", "action": "tap", "nodeRef": 1}),
	}
	got, err := service.performTool(context.Background(), session, model.GenerateCapability, reply)
	if err == nil || err.Error() != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("performTool error = %v, want AGENT_TOOL_NOT_ALLOWED", err)
	}
	if dispatched {
		t.Fatal("disallowed device action reached dispatch")
	}
	if got.Status != StatusFailed || got.Error != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("session = %q/%q, want failed/AGENT_TOOL_NOT_ALLOWED", got.Status, got.Error)
	}
	if got.Pending != nil {
		t.Fatalf("disallowed tool created approval: %#v", got.Pending)
	}
	last := got.Messages[len(got.Messages)-1]
	if last.Data["method"] != "device.act" || last.Data["capability"] != model.GenerateCapability {
		t.Fatalf("policy rejection metadata = %#v", last.Data)
	}
	stored, _, err := service.get(context.Background(), "ws-policy", session.ID)
	if err != nil {
		t.Fatalf("reload rejected session: %v", err)
	}
	if stored.Status != StatusFailed || stored.Error != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("persisted session = %q/%q", stored.Status, stored.Error)
	}
}

func TestPerformToolSeparatesMalformedRepliesFromToolPolicy(t *testing.T) {
	service := newTestService(t)
	dispatched := 0
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched++
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	cases := []struct {
		name          string
		reply         Action
		wantStatus    string
		wantError     string
		wantReturnErr bool
		wantPending   bool
	}{
		{
			name:        "missing method",
			reply:       Action{Type: ActionTool},
			wantStatus:  StatusWaitingUser,
			wantError:   "AGENT_MODEL_ACTION_INVALID",
			wantPending: true,
		},
		{
			name:        "unknown method",
			reply:       Action{Type: ActionTool, Method: "device.explode", Params: rawParams(t, map[string]any{})},
			wantStatus:  StatusWaitingUser,
			wantError:   "AGENT_MODEL_ACTION_INVALID",
			wantPending: true,
		},
		{
			name:        "invalid params on role-disallowed method",
			reply:       Action{Type: ActionTool, Method: "device.act", Params: json.RawMessage(`[]`)},
			wantStatus:  StatusWaitingUser,
			wantError:   "AGENT_MODEL_ACTION_INVALID",
			wantPending: true,
		},
		{
			name:          "valid role-disallowed method",
			reply:         Action{Type: ActionTool, Method: "device.act", Params: rawParams(t, map[string]any{"deviceId": "dev-1", "action": "tap", "nodeRef": 1})},
			wantStatus:    StatusFailed,
			wantError:     "AGENT_TOOL_NOT_ALLOWED",
			wantReturnErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := Session{
				ID:          store.ID("agent"),
				WorkspaceID: "ws-policy",
				Target:      Target{WorkspaceID: "ws-policy"},
				Status:      StatusPlanning,
				Turn:        1,
			}
			got, err := service.performTool(context.Background(), session, model.GenerateCapability, tc.reply)
			if (err != nil) != tc.wantReturnErr {
				t.Fatalf("performTool error = %v, wantReturnErr = %v", err, tc.wantReturnErr)
			}
			if tc.wantReturnErr && err.Error() != tc.wantError {
				t.Fatalf("performTool error = %v, want %s", err, tc.wantError)
			}
			if got.Status != tc.wantStatus || got.Error != tc.wantError {
				t.Fatalf("session status/error = %s/%s, want %s/%s", got.Status, got.Error, tc.wantStatus, tc.wantError)
			}
			if (got.Pending != nil) != tc.wantPending {
				t.Fatalf("session pending = %#v, wantPending = %v", got.Pending, tc.wantPending)
			}
			if dispatched != 0 {
				t.Fatalf("unexpected tool dispatch: %d", dispatched)
			}
		})
	}
}

func TestGeneratePlanningToolStillDispatches(t *testing.T) {
	service := newTestService(t)
	var (
		calls        int
		gotWorkspace string
		gotMethod    string
	)
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		calls++
		gotWorkspace, gotMethod = workspace, method
		return nil, errors.New("TEST_STOP")
	}
	session := Session{
		ID:          "agent_planning_tool",
		WorkspaceID: "ws-plan",
		Target:      Target{WorkspaceID: "ws-plan"},
		Status:      StatusPlanning,
		Turn:        1,
	}
	reply := Action{Type: ActionTool, Method: "task.plan", Params: rawParams(t, map[string]any{"text": "plan a case"})}
	_, err := service.performTool(context.Background(), session, model.GenerateCapability, reply)
	if err == nil || err.Error() != "TEST_STOP" {
		t.Fatalf("performTool error = %v, want TEST_STOP", err)
	}
	if calls != 1 || gotWorkspace != "ws-plan" || gotMethod != "task.plan" {
		t.Fatalf("planning dispatch = %d calls, workspace %q, method %q", calls, gotWorkspace, gotMethod)
	}
}

func TestPluginInvokeChecksActionCapabilityBeforeApproval(t *testing.T) {
	service := newTestService(t)
	dispatched := false
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = true
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	service.ReviewPlugin = func(ctx context.Context, workspace, pluginID, actionID string) (PluginReview, error) {
		if workspace != "ws-plugin" || pluginID != "demo" {
			t.Fatalf("unexpected plugin review target: %s %s %s", workspace, pluginID, actionID)
		}
		switch actionID {
		case "demo.read":
			return PluginReview{Version: "1.2.3", Summary: "read action"}, nil
		case "demo.execute":
			return PluginReview{Version: "1.2.3", Summary: "device action", RequiresDecide: true}, nil
		default:
			return PluginReview{}, errors.New("PLUGIN_ACTION_NOT_FOUND")
		}
	}
	session := Session{
		ID:          "agent_plugin_policy",
		WorkspaceID: "ws-plugin",
		Target:      Target{WorkspaceID: "ws-plugin"},
		Status:      StatusPlanning,
		Turn:        1,
	}
	deviceAction := Action{
		Type:   ActionTool,
		Method: "plugin.invoke",
		Params: rawParams(t, map[string]any{"pluginId": "demo", "action": "demo.execute"}),
	}
	got, err := service.performTool(context.Background(), session, model.GenerateCapability, deviceAction)
	if err == nil || err.Error() != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("generate device plugin error = %v, want AGENT_TOOL_NOT_ALLOWED", err)
	}
	if dispatched || got.Pending != nil {
		t.Fatalf("blocked plugin action dispatched=%v pending=%#v", dispatched, got.Pending)
	}
	session.Revision = got.Revision

	readAction := Action{
		Type:   ActionTool,
		Method: "plugin.invoke",
		Params: rawParams(t, map[string]any{"pluginId": "demo", "action": "demo.read"}),
	}
	got, err = service.performTool(context.Background(), session, model.GenerateCapability, readAction)
	if err != nil {
		t.Fatalf("generate read plugin action: %v", err)
	}
	if got.Pending == nil || got.Pending.ID == "" || got.Pending.Method != "plugin.invoke" {
		t.Fatalf("read plugin action approval = %#v", got.Pending)
	}
	if params := decode(got.Pending.Params); params["expectedVersion"] != "1.2.3" {
		t.Fatalf("read plugin approval params = %#v", params)
	}
	if got.Pending.Reason != "read action" {
		t.Fatalf("read plugin approval reason = %q", got.Pending.Reason)
	}
	session.Revision = got.Revision

	got, err = service.performTool(context.Background(), session, model.DecideCapability, deviceAction)
	if err != nil {
		t.Fatalf("decide device plugin action: %v", err)
	}
	if got.Pending == nil || got.Pending.Reason != "device action" {
		t.Fatalf("decide plugin approval = %#v", got.Pending)
	}
	if params := decode(got.Pending.Params); params["expectedVersion"] != "1.2.3" {
		t.Fatalf("decide plugin approval params = %#v", params)
	}
	if dispatched {
		t.Fatal("plugin action dispatched before approval")
	}
}

func TestLoopPromptPublishesCapabilityWhitelist(t *testing.T) {
	planning := loopPrompt(Session{ID: "agent_prompt", WorkspaceID: "ws-prompt", Target: Target{WorkspaceID: "ws-prompt"}, Status: StatusPlanning, Turn: 1}, model.GenerateCapability, nil)
	if !strings.Contains(planning, `Model capability: generate.`) || !strings.Contains(planning, `"capability":"generate"`) {
		t.Fatalf("generate prompt missing explicit capability:\n%s", planning[:min(len(planning), 400)])
	}
	for _, want := range []string{"- device.observe", "- task.plan", "- case.save", "- catalog.plan"} {
		if !strings.Contains(planning, want) {
			t.Errorf("generate prompt missing %q", want)
		}
	}
	for _, blocked := range []string{"- device.act", "- app.launch", "- run.start", "- capture.start", "- case.qualify", "- task.start"} {
		if strings.Contains(planning, blocked) {
			t.Errorf("generate prompt exposes %q", blocked)
		}
	}

	deciding := loopPrompt(Session{
		ID:          "agent_decide_prompt",
		WorkspaceID: "ws-prompt",
		Target:      Target{WorkspaceID: "ws-prompt"},
		Status:      StatusPlanning,
		Turn:        1,
		Screen:      &liveScreen{ObservationID: "obs-1"},
	}, model.DecideCapability, nil)
	if !strings.Contains(deciding, `Model capability: decide.`) || !strings.Contains(deciding, "Allowed methods: ") ||
		!strings.Contains(deciding, "device.act") {
		t.Fatalf("decide prompt missing capability or live action:\n%s", deciding[:min(len(deciding), 400)])
	}
	if strings.Contains(deciding, "Allowed methods (call them with exactly these params):") {
		t.Fatalf("decide prompt fell back to generic planning catalog:\n%s", deciding[:min(len(deciding), 400)])
	}
}
