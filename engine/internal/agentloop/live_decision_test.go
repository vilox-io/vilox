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

type recordedModelTurn struct {
	kind      string
	workspace string
	owner     string
	system    string
	prompt    string
}

type recordedToolDispatch struct {
	method string
	params map[string]any
}

func openLiveDecisionService(t *testing.T) *Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	// These tests exercise model handoff and observation freshness on fixture
	// screens. Declaring a resettable test scope keeps their device input
	// direct, exactly as a real test-data workspace would. Scope gating
	// itself is covered in datascope_test.go.
	resolver := func(ctx context.Context, req ScopeRequest) (ScopeResolution, error) {
		return ScopeResolution{Scope: ScopeResettableTest, Fingerprint: "fixture"}, nil
	}
	return &Service{Store: db, Activities: &Activities{}, ResolveDataScope: resolver}
}

func liveObservationResult(appID string) map[string]any {
	return map[string]any{
		"source": "live",
		"stale":  false,
		"appId":  appID,
		"tree": []any{
			map[string]any{"id": "screen", "text": "Screen", "enabled": true},
			map[string]any{"id": "open", "text": "Open", "enabled": true, "clickable": true},
		},
	}
}

func observationResult(source string, stale any, appID string) map[string]any {
	result := liveObservationResult(appID)
	result["source"] = source
	if stale == nil {
		delete(result, "stale")
	} else {
		result["stale"] = stale
	}
	return result
}

func copyDispatchParams(params map[string]any) map[string]any {
	return decode(encode(params))
}

func encodeAction(t *testing.T, action map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(action)
	if err != nil {
		t.Fatalf("marshal model action: %v", err)
	}
	return raw
}

func decodeLoopSession(t *testing.T, prompt string) map[string]any {
	t.Helper()
	const marker = "Session:\n"
	index := strings.Index(prompt, marker)
	if index < 0 {
		t.Fatalf("loop prompt missing session JSON:\n%s", prompt)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(prompt[index+len(marker):]), &view); err != nil {
		t.Fatalf("decode loop prompt session: %v\n%s", err, prompt)
	}
	return view
}

func TestLiveOnlyCreateRunsAppLaunchOnFirstStep(t *testing.T) {
	service := openLiveDecisionService(t)
	var turns []recordedModelTurn
	var dispatched []recordedToolDispatch

	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{
			kind: model.DecideCapability, workspace: workspace, owner: owner, system: system, prompt: prompt,
		})
		switch len(turns) {
		case 1:
			if !strings.Contains(system, livePrompt) || !strings.Contains(system, decideCapabilityPrompt) {
				t.Fatalf("liveOnly first step did not use live prompt:\n%s", system)
			}
			if strings.Contains(system, "You are Vilox's mobile test") {
				t.Fatalf("liveOnly first step used planning prompt:\n%s", system)
			}
			return encodeAction(t, map[string]any{
				"type": "tool", "method": "app.launch", "params": map[string]any{},
			}), nil
		case 2:
			return encodeAction(t, map[string]any{
				"type": "done", "text": "launched",
				"result": map[string]any{"summary": "launched"},
			}), nil
		default:
			t.Fatalf("unexpected Decide call %d", len(turns))
			return nil, nil
		}
	}
	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		t.Fatal("generate called for liveOnly cold start")
		return nil, nil
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = append(dispatched, recordedToolDispatch{method: method, params: copyDispatchParams(params)})
		switch method {
		case "app.launch":
			return map[string]any{"ok": true}, nil
		case "device.observe":
			return liveObservationResult("dev.vilox.fixture"), nil
		default:
			t.Fatalf("unexpected dispatch %s", method)
			return nil, nil
		}
	}

	session, err := service.Create(context.Background(), "ws-cold", map[string]any{
		"text":     "open the target app",
		"target":   map[string]any{"deviceId": "dev-cold", "app": "dev.vilox.fixture"},
		"liveOnly": true,
	})
	if err != nil {
		t.Fatalf("Create liveOnly cold start: %v", err)
	}
	if session.Status != StatusDone {
		t.Fatalf("session status = %q, want done", session.Status)
	}
	if len(turns) != 2 || turns[0].kind != model.DecideCapability || turns[1].kind != model.DecideCapability {
		t.Fatalf("model turns = %#v", turns)
	}
	if len(dispatched) != 2 || dispatched[0].method != "app.launch" || dispatched[1].method != "device.observe" {
		t.Fatalf("tool dispatch order = %#v", dispatched)
	}
	launch := dispatched[0].params
	if launch["deviceId"] != "dev-cold" || launch["appId"] != "dev.vilox.fixture" {
		t.Fatalf("app.launch target params = %#v", launch)
	}
	if _, ok := launch["arguments"]; ok {
		t.Fatalf("liveOnly app.launch kept model-supplied arguments: %#v", launch)
	}
	if _, ok := launch["abilityName"]; ok {
		t.Fatalf("liveOnly app.launch kept model-supplied abilityName: %#v", launch)
	}
	if session.Screen == nil || session.Screen.AppID != "dev.vilox.fixture" {
		t.Fatalf("session did not retain readback screen: %#v", session.Screen)
	}
}

func TestObserveHandsOffToUnifiedLiveDecision(t *testing.T) {
	service := openLiveDecisionService(t)
	var turns []recordedModelTurn
	var dispatched []recordedToolDispatch

	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{
			kind: model.GenerateCapability, workspace: workspace, owner: owner, system: system, prompt: prompt,
		})
		if len(turns) != 1 {
			t.Fatalf("Generate called again after entering decide: %#v", turns)
		}
		if !strings.Contains(system, systemPrompt) || strings.Contains(system, "Explore the target mobile app.") {
			t.Fatalf("generate step did not use planning prompt:\n%s", system)
		}
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "device.observe",
			"params": map[string]any{"deviceId": "dev-1", "tree": true},
		}), nil
	}
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{
			kind: model.DecideCapability, workspace: workspace, owner: owner, system: system, prompt: prompt,
		})
		decisions := 0
		for _, turn := range turns {
			if turn.kind == model.DecideCapability {
				decisions++
			}
		}
		if !strings.Contains(system, livePrompt) || !strings.Contains(system, decideCapabilityPrompt) {
			t.Fatalf("decide call %d did not use live prompt:\n%s", decisions, system)
		}
		if strings.Contains(system, "You are Vilox's mobile test") {
			t.Fatalf("decide call %d used planning prompt:\n%s", decisions, system)
		}
		if !strings.HasPrefix(prompt, "Model capability: decide.\nAllowed methods: ") {
			t.Fatalf("decide call %d did not use live loop prompt:\n%s", decisions, prompt[:min(len(prompt), 400)])
		}
		if strings.Contains(prompt, "Allowed methods (call them with exactly these params):") {
			t.Fatalf("decide call %d used planning method catalog:\n%s", decisions, prompt[:min(len(prompt), 400)])
		}
		view := decodeLoopSession(t, prompt)
		if view["capability"] != model.DecideCapability {
			t.Fatalf("decide call %d capability = %#v", decisions, view["capability"])
		}
		if _, ok := view["model"]; ok {
			t.Fatalf("decide call %d included generate-only model routing: %#v", decisions, view["model"])
		}
		messages, _ := view["messages"].([]any)
		if len(messages) != 1 {
			t.Fatalf("decide call %d messages were not reduced to the user input: %#v", decisions, view["messages"])
		}
		if message, _ := messages[0].(map[string]any); message["role"] != MessageUser {
			t.Fatalf("decide call %d retained non-user message: %#v", decisions, messages[0])
		}
		switch decisions {
		case 1:
			return encodeAction(t, map[string]any{
				"type": "tool", "method": "app.launch", "params": map[string]any{},
			}), nil
		case 2:
			return encodeAction(t, map[string]any{
				"type": "tool", "method": "device.act",
				"params": map[string]any{"action": "tap", "nodeRef": 2},
			}), nil
		case 3:
			return encodeAction(t, map[string]any{
				"type": "done", "text": "observed and tapped",
				"result": map[string]any{"summary": "ok"},
			}), nil
		default:
			t.Fatalf("unexpected Decide call %d", decisions)
			return nil, nil
		}
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = append(dispatched, recordedToolDispatch{method: method, params: copyDispatchParams(params)})
		switch method {
		case "device.observe":
			return liveObservationResult("dev.vilox.fixture"), nil
		case "app.launch", "device.act":
			return map[string]any{"ok": true}, nil
		default:
			t.Fatalf("unexpected dispatch %s", method)
			return nil, nil
		}
	}

	session, err := service.Create(context.Background(), "ws-observe", map[string]any{
		"text":   "tap open",
		"target": map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
	})
	if err != nil {
		t.Fatalf("Create observe to decide: %v", err)
	}
	if session.Status != StatusDone {
		t.Fatalf("session status = %q, want done", session.Status)
	}
	if len(turns) != 4 || turns[0].kind != model.GenerateCapability ||
		turns[1].kind != model.DecideCapability || turns[2].kind != model.DecideCapability || turns[3].kind != model.DecideCapability {
		t.Fatalf("model turn order = %#v", turns)
	}
	wantDispatches := []string{"device.observe", "app.launch", "device.observe", "device.observe", "device.act", "device.observe"}
	if len(dispatched) != len(wantDispatches) {
		t.Fatalf("tool dispatch count = %d, want %d: %#v", len(dispatched), len(wantDispatches), dispatched)
	}
	for index, want := range wantDispatches {
		if dispatched[index].method != want {
			t.Fatalf("dispatch %d = %q, want %q: %#v", index, dispatched[index].method, want, dispatched)
		}
	}
	launch := dispatched[1].params
	if launch["deviceId"] != "dev-1" || launch["appId"] != "dev.vilox.fixture" {
		t.Fatalf("non-liveOnly decide app.launch target params = %#v", launch)
	}
	if len(session.Calls) != 5 {
		t.Fatalf("recorded tool calls = %d, want 5: %#v", len(session.Calls), session.Calls)
	}
	act := dispatched[4].params
	if act["deviceId"] != "dev-1" || act["action"] != "tap" {
		t.Fatalf("non-liveOnly decide device.act params = %#v", act)
	}
	if act["observationId"] != session.Calls[2].ID {
		t.Fatalf("device.act observationId = %v, want %q", act["observationId"], session.Calls[2].ID)
	}
	if act["expectedApp"] != "dev.vilox.fixture" {
		t.Fatalf("device.act expectedApp = %v, want dev.vilox.fixture", act["expectedApp"])
	}
	selector, _ := act["selector"].(map[string]any)
	if selector["id"] != "open" || selector["text"] != nil {
		t.Fatalf("device.act selector = %#v, want id open", selector)
	}
}

func TestLiveDecisionRejectsStaleAndNonLiveObservations(t *testing.T) {
	cases := []struct {
		name   string
		source string
		stale  any
	}{
		{name: "stale live frame", source: "live", stale: true},
		{name: "stale execution evidence", source: "run-evidence", stale: true},
		{name: "non-live source", source: "run-evidence", stale: false},
		{name: "missing stale flag", source: "live", stale: nil},
		{name: "missing stale on execution evidence", source: "run-evidence", stale: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := openLiveDecisionService(t)
			var turns []recordedModelTurn
			observeCalls := 0
			service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				turns = append(turns, recordedModelTurn{kind: model.GenerateCapability, system: system, prompt: prompt})
				return encodeAction(t, map[string]any{
					"type": "tool", "method": "device.observe",
					"params": map[string]any{"deviceId": "dev-1"},
				}), nil
			}
			service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				turns = append(turns, recordedModelTurn{kind: model.DecideCapability, system: system, prompt: prompt})
				if !strings.Contains(system, livePrompt) {
					t.Fatalf("decide did not use live prompt:\n%s", system)
				}
				return encodeAction(t, map[string]any{
					"type": "tool", "method": "device.observe", "params": map[string]any{},
				}), nil
			}
			service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
				if method != "device.observe" {
					t.Fatalf("unexpected dispatch %s", method)
				}
				observeCalls++
				if observeCalls == 1 {
					return liveObservationResult("dev.vilox.fixture"), nil
				}
				return observationResult(tc.source, tc.stale, "dev.vilox.fixture"), nil
			}

			session, err := service.Create(context.Background(), "ws-stale-observe", map[string]any{
				"text":   "observe",
				"target": map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
			})
			if err == nil || err.Error() != "AGENT_LIVE_OBSERVATION_REQUIRED" {
				t.Fatalf("Create error = %v, want AGENT_LIVE_OBSERVATION_REQUIRED", err)
			}
			if session.Status != StatusFailed || session.Error != "AGENT_LIVE_OBSERVATION_REQUIRED" {
				t.Fatalf("session = %q/%q, want failed/AGENT_LIVE_OBSERVATION_REQUIRED", session.Status, session.Error)
			}
			if observeCalls != 2 {
				t.Fatalf("device.observe calls = %d, want 2", observeCalls)
			}
			if len(turns) != 2 || turns[0].kind != model.GenerateCapability || turns[1].kind != model.DecideCapability {
				t.Fatalf("model turns after stale rejection = %#v", turns)
			}
		})
	}
}

func TestLiveDecisionRejectsStaleReadbackAfterAction(t *testing.T) {
	service := openLiveDecisionService(t)
	var turns []recordedModelTurn
	observeCalls := 0
	actionCalls := 0

	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{kind: model.GenerateCapability, system: system, prompt: prompt})
		if len(turns) > 1 {
			t.Fatalf("session fell back to generate after entering decide: %#v", turns)
		}
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "device.observe",
			"params": map[string]any{"deviceId": "dev-1"},
		}), nil
	}
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{kind: model.DecideCapability, system: system, prompt: prompt})
		if !strings.Contains(system, livePrompt) {
			t.Fatalf("decide did not use live prompt:\n%s", system)
		}
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "device.act",
			"params": map[string]any{"action": "tap", "nodeRef": 2},
		}), nil
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		switch method {
		case "device.observe":
			observeCalls++
			if observeCalls == 3 {
				return observationResult("run-evidence", true, "dev.vilox.fixture"), nil
			}
			return liveObservationResult("dev.vilox.fixture"), nil
		case "device.act":
			actionCalls++
			return map[string]any{"ok": true}, nil
		default:
			t.Fatalf("unexpected dispatch %s", method)
			return nil, nil
		}
	}

	session, err := service.Create(context.Background(), "ws-stale-readback", map[string]any{
		"text":   "tap open",
		"target": map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
	})
	if err == nil || err.Error() != "AGENT_LIVE_OBSERVATION_REQUIRED" {
		t.Fatalf("Create error = %v, want AGENT_LIVE_OBSERVATION_REQUIRED", err)
	}
	if session.Status != StatusFailed || session.Error != "AGENT_LIVE_OBSERVATION_REQUIRED" {
		t.Fatalf("session = %q/%q, want failed/AGENT_LIVE_OBSERVATION_REQUIRED", session.Status, session.Error)
	}
	if actionCalls != 1 || observeCalls != 3 {
		t.Fatalf("calls = %d actions, %d observations; want 1 action and 3 observations", actionCalls, observeCalls)
	}
	if len(turns) != 2 || turns[0].kind != model.GenerateCapability || turns[1].kind != model.DecideCapability {
		t.Fatalf("model turns after stale readback = %#v", turns)
	}
}

func TestObserveIntoDecideBindsObservedScreenWithoutTarget(t *testing.T) {
	service := openLiveDecisionService(t)
	var turns []recordedModelTurn
	var dispatched []recordedToolDispatch

	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{kind: model.GenerateCapability, system: system, prompt: prompt})
		if len(turns) != 1 {
			t.Fatalf("Generate called again after entering decide: %#v", turns)
		}
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "device.observe",
			"params": map[string]any{"deviceId": "dev-observed", "tree": true},
		}), nil
	}
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{kind: model.DecideCapability, system: system, prompt: prompt})
		if !strings.Contains(system, livePrompt) {
			t.Fatalf("decide after targetless observe did not use live prompt:\n%s", system)
		}
		decisions := len(turns) - 1
		switch decisions {
		case 1:
			return encodeAction(t, map[string]any{
				"type": "tool", "method": "app.launch", "params": map[string]any{},
			}), nil
		default:
			return encodeAction(t, map[string]any{
				"type": "done", "text": "launched observed app",
				"result": map[string]any{"summary": "ok"},
			}), nil
		}
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched = append(dispatched, recordedToolDispatch{method: method, params: copyDispatchParams(params)})
		switch method {
		case "device.observe":
			return liveObservationResult("dev.vilox.fixture"), nil
		case "app.launch":
			return map[string]any{"ok": true}, nil
		default:
			t.Fatalf("unexpected dispatch %s", method)
			return nil, nil
		}
	}

	session, err := service.Create(context.Background(), "ws-open-target", map[string]any{
		"text": "observe then launch",
	})
	if err != nil {
		t.Fatalf("Create targetless observe to decide: %v", err)
	}
	if session.Status != StatusDone {
		t.Fatalf("session status = %q, want done", session.Status)
	}
	if session.Target.DeviceID != "" || session.Target.App != nil {
		t.Fatalf("targetless session gained a fixed target: %#v", session.Target)
	}
	if len(dispatched) != 3 || dispatched[0].method != "device.observe" ||
		dispatched[1].method != "app.launch" || dispatched[2].method != "device.observe" {
		t.Fatalf("tool dispatch order = %#v", dispatched)
	}
	launch := dispatched[1].params
	if launch["deviceId"] != "dev-observed" || launch["appId"] != "dev.vilox.fixture" {
		t.Fatalf("app.launch did not bind the observed screen: %#v", launch)
	}
}

func TestLibrarySessionsRemainReadOnly(t *testing.T) {
	service := openLiveDecisionService(t)
	var turns []recordedModelTurn
	dispatched := 0

	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched++
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		t.Fatal("library session entered decide")
		return nil, nil
	}
	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		turns = append(turns, recordedModelTurn{kind: model.GenerateCapability, system: system, prompt: prompt})
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "device.observe",
			"params": map[string]any{"deviceId": "dev-1"},
		}), nil
	}

	session, err := service.Create(context.Background(), "ws-library", map[string]any{
		"text": "show runs", "library": true,
	})
	if err == nil || err.Error() != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("Create library error = %v, want AGENT_TOOL_NOT_ALLOWED", err)
	}
	if session.Status != StatusFailed || session.Error != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("library session = %q/%q, want failed/AGENT_TOOL_NOT_ALLOWED", session.Status, session.Error)
	}
	if dispatched != 0 {
		t.Fatalf("library session dispatched %d tools", dispatched)
	}
	if len(turns) != 1 || turns[0].kind != model.GenerateCapability {
		t.Fatalf("library model turns = %#v", turns)
	}
	if !strings.Contains(turns[0].system, systemPrompt) || !strings.Contains(turns[0].system, generateCapabilityPrompt) {
		t.Fatalf("library session did not use planning prompt:\n%s", turns[0].system)
	}
	if !strings.Contains(turns[0].prompt, "read-only conversation") || strings.Contains(turns[0].prompt, "- device.observe") {
		t.Fatalf("library session prompt was not read-only:\n%s", turns[0].prompt)
	}
	if _, err := service.Create(context.Background(), "ws-library", map[string]any{
		"text": "show runs", "library": true, "liveOnly": true,
	}); err == nil || err.Error() != "AGENT_LIBRARY_TARGET_CONFLICT" {
		t.Fatalf("library liveOnly error = %v, want AGENT_LIBRARY_TARGET_CONFLICT", err)
	}
}

func TestGenerateStageCannotDispatchDeviceWritesBeforeObservation(t *testing.T) {
	service := openLiveDecisionService(t)
	dispatched := 0

	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		dispatched++
		return nil, errors.New("SHOULD_NOT_DISPATCH")
	}
	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		return encodeAction(t, map[string]any{
			"type": "tool", "method": "app.launch", "params": map[string]any{},
		}), nil
	}
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		t.Fatal("generate write rejection entered decide")
		return nil, nil
	}

	session, err := service.Create(context.Background(), "ws-generate", map[string]any{
		"text":   "plan first",
		"target": map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
	})
	if err == nil || err.Error() != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("Create generate write error = %v, want AGENT_TOOL_NOT_ALLOWED", err)
	}
	if dispatched != 0 {
		t.Fatalf("generate stage dispatched %d device writes", dispatched)
	}
	if session.Status != StatusFailed || session.Error != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("generate session = %q/%q, want failed/AGENT_TOOL_NOT_ALLOWED", session.Status, session.Error)
	}
}

func TestLiveDecisionCoversEveryDecideState(t *testing.T) {
	liveStates := []Session{
		{LiveOnly: true},
		{Screen: &liveScreen{ObservationID: "obs-1"}},
		{Web: &webScreen{}},
		{LiveOnly: true, Screen: &liveScreen{ObservationID: "obs-1"}},
	}
	for _, session := range liveStates {
		if !session.liveDecision() {
			t.Fatalf("liveDecision() = false for %#v", session)
		}
		prompt := loopPrompt(session, model.DecideCapability, nil)
		if !strings.HasPrefix(prompt, "Model capability: decide.\nAllowed methods: ") {
			t.Fatalf("decide state did not use live loop prompt:\n%s", prompt[:min(len(prompt), 400)])
		}
		if strings.Contains(prompt, "Allowed methods (call them with exactly these params):") {
			t.Fatalf("decide state retained planning method catalog:\n%s", prompt[:min(len(prompt), 400)])
		}
	}
	if (Session{}).liveDecision() {
		t.Fatal("planning session reported liveDecision() = true")
	}
	if (Session{Library: true, Screen: &liveScreen{}, LiveOnly: true}).liveDecision() {
		t.Fatal("library session reported liveDecision() = true")
	}
	planning := loopPrompt(Session{}, model.GenerateCapability, nil)
	if !strings.Contains(planning, "Allowed methods (call them with exactly these params):") {
		t.Fatalf("generate planning prompt lost method catalog:\n%s", planning[:min(len(planning), 400)])
	}
	library := loopPrompt(Session{Library: true, Screen: &liveScreen{}}, model.GenerateCapability, nil)
	if !strings.Contains(library, "read-only conversation") {
		t.Fatalf("library loop prompt lost read-only contract:\n%s", library[:min(len(library), 400)])
	}
}
