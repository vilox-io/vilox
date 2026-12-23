package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/internal/model"
)

// recordWireRejection mirrors the gateway's capture of a strict-decode
// rejection into the session's call history before the error surfaces.
func recordWireRejection(ctx context.Context) {
	if capture, ok := model.CallRecorder(ctx); ok {
		capture(map[string]any{"errorCode": "MODEL_OUTPUT_INVALID", "outputInvalidStage": "wire_schema"})
	}
}

func TestInvalidModelReplyStaysWaitingWithoutAutomaticRetry(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantError string
		wantStep  int
	}{
		{name: "syntax error", raw: `{"type":`, wantError: "AGENT_MODEL_JSON_INVALID", wantStep: 0},
		{name: "wrong field type", raw: `{"type":"done","text":123}`, wantError: "AGENT_MODEL_FIELD_INVALID", wantStep: 0},
		{name: "unknown action type", raw: `{"type":"submit","method":"","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "missing action type", raw: `{}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool missing method", raw: `{"type":"tool","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool empty method", raw: `{"type":"tool","method":"","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool whitespace method", raw: `{"type":"tool","method":"   ","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool padded known method", raw: `{"type":"tool","method":" device.observe ","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool null method", raw: `{"type":"tool","method":null,"params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool unknown method", raw: `{"type":"tool","method":"device.explode","params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool numeric method", raw: `{"type":"tool","method":7,"params":{},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 0},
		{name: "tool array params", raw: `{"type":"tool","method":"device.observe","params":[],"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool null params", raw: `{"type":"tool","method":"device.observe","params":null,"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "tool string params", raw: `{"type":"tool","method":"device.observe","params":"value","text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "malformed params on role-disallowed method", raw: `{"type":"tool","method":"case.list","params":[],"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "non-tool with non-empty method", raw: `{"type":"done","method":"device.observe","params":{},"text":"ok","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "non-tool with non-empty params", raw: `{"type":"wait","method":"","params":{"x":1},"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "non-tool with array params", raw: `{"type":"done","method":"","params":[],"text":"ok","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "non-tool with null tool fields", raw: `{"type":"ask","method":null,"params":null,"text":"","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "non-tool with numeric method", raw: `{"type":"done","method":7,"params":{},"text":"ok","result":{},"reason":""}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := openLiveDecisionService(t)
			modelCalls := 0
			toolCalls := 0
			service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				modelCalls++
				return []byte(tc.raw), nil
			}
			service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				t.Fatal("generate called for live-only invalid reply")
				return nil, nil
			}
			service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
				toolCalls++
				return nil, errors.New("unexpected tool dispatch")
			}

			session, err := service.Create(context.Background(), "ws-invalid-reply", map[string]any{
				"text":     "do the task",
				"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
				"liveOnly": true,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if session.Status != StatusWaitingUser || session.Error != tc.wantError {
				t.Fatalf("session = %s/%s, want waiting_user/%s", session.Status, session.Error, tc.wantError)
			}
			if session.Step != tc.wantStep {
				t.Fatalf("session step = %d, want %d", session.Step, tc.wantStep)
			}
			if modelCalls != 1 || toolCalls != 0 {
				t.Fatalf("calls = %d model, %d tools; want 1 model and 0 tools", modelCalls, toolCalls)
			}
			encoded, err := json.Marshal(session)
			if err != nil {
				t.Fatalf("encode session: %v", err)
			}
			if strings.Contains(string(encoded), tc.raw) {
				t.Fatalf("raw model text leaked into session: %s", encoded)
			}

			stepped, err := service.Step(context.Background(), "ws-invalid-reply", map[string]any{"sessionId": session.ID})
			if err != nil {
				t.Fatalf("Step: %v", err)
			}
			if stepped.Status != StatusWaitingUser || stepped.Error != tc.wantError {
				t.Fatalf("Step session = %s/%s, want waiting_user/%s", stepped.Status, stepped.Error, tc.wantError)
			}
			if modelCalls != 1 || toolCalls != 0 {
				t.Fatalf("Step retried model or dispatched tools: %d model, %d tools", modelCalls, toolCalls)
			}
		})
	}
}

func TestWireRejectedDecisionReasksTwiceThenParks(t *testing.T) {
	service := openLiveDecisionService(t)
	modelCalls := 0
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		modelCalls++
		if modelCalls <= 3 {
			recordWireRejection(ctx)
			return nil, model.NewOutputInvalidError("wire_schema")
		}
		return []byte(`{"type":"done","method":"","params":{},"text":"finished","result":{},"reason":""}`), nil
	}
	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		t.Fatal("generate called for live-only wire rejection")
		return nil, nil
	}

	session, err := service.Create(context.Background(), "ws-wire-repair", map[string]any{
		"text":     "do the task",
		"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
		"liveOnly": true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if session.Status != StatusWaitingUser || session.Error != "MODEL_OUTPUT_INVALID" {
		t.Fatalf("session = %s/%s, want waiting_user/MODEL_OUTPUT_INVALID", session.Status, session.Error)
	}
	if modelCalls != 3 {
		t.Fatalf("model calls = %d, want 3: one rejection and two bounded repair re-asks", modelCalls)
	}
	if session.Step != 0 {
		t.Fatalf("session step = %d, want 0: no rejected decision may count as executed", session.Step)
	}
	repairMessages := 0
	for _, message := range session.Messages {
		if message.Role == MessageSystem && strings.Contains(message.Text, "传输格式") {
			repairMessages++
		}
		if strings.Contains(message.Text, "wire_schema") || strings.Contains(message.Text, "params") && message.Role == MessageSystem && message.Data == nil {
			t.Fatalf("repair feedback leaks wire internals: %+v", message)
		}
	}
	if repairMessages != 2 {
		t.Fatalf("repair feedback messages = %d, want exactly 2 for the two bounded repairs", repairMessages)
	}
	for _, message := range session.Messages {
		if strings.Contains(message.Text, "wire_schema") {
			t.Fatalf("user-facing message leaks wire internals: %+v", message)
		}
	}
	if len(session.ModelCalls) != 3 {
		t.Fatalf("model call records = %d, want 3", len(session.ModelCalls))
	}
	for _, call := range session.ModelCalls {
		if call["errorCode"] != "MODEL_OUTPUT_INVALID" || call["outputInvalidStage"] != "wire_schema" {
			t.Fatalf("safe rejection metadata missing from call record: %+v", call)
		}
	}

	stepped, err := service.Step(context.Background(), "ws-wire-repair", map[string]any{"sessionId": session.ID})
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if stepped.Status != StatusWaitingUser || stepped.Error != "MODEL_OUTPUT_INVALID" {
		t.Fatalf("Step session = %s/%s, want waiting_user/MODEL_OUTPUT_INVALID", stepped.Status, stepped.Error)
	}
	if modelCalls != 3 {
		t.Fatalf("Step re-asked the model beyond the repair budget: %d calls", modelCalls)
	}
}

func TestWireRepairSucceedsOnReask(t *testing.T) {
	service := openLiveDecisionService(t)
	modelCalls := 0
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		modelCalls++
		if modelCalls == 1 {
			recordWireRejection(ctx)
			return nil, model.NewOutputInvalidError("wire_schema")
		}
		return []byte(`{"type":"done","method":"","params":{},"text":"finished","result":{},"reason":""}`), nil
	}
	session, err := service.Create(context.Background(), "ws-wire-repair-ok", map[string]any{
		"text":     "do the task",
		"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
		"liveOnly": true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if session.Status != StatusDone {
		t.Fatalf("session = %s/%s, want done after a successful repair re-ask", session.Status, session.Error)
	}
	if modelCalls != 2 {
		t.Fatalf("model calls = %d, want 2: rejection then successful repair", modelCalls)
	}
}

func TestLegalNonToolReplyAllowsEmptyToolFields(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantStatus  string
		wantError   string
		wantPending bool
	}{
		{
			name:       "done",
			raw:        `{"type":"done","method":"","params":{},"text":"observed","result":{"summary":"observed"},"reason":""}`,
			wantStatus: StatusDone,
		},
		{
			name:        "ask",
			raw:         `{"type":"ask","method":"","params":{},"text":"need input","result":{},"reason":"clarify"}`,
			wantStatus:  StatusWaitingUser,
			wantPending: true,
		},
		{
			name:       "fail",
			raw:        `{"type":"fail","method":"","params":{},"text":"cannot continue","result":{},"reason":""}`,
			wantStatus: StatusFailed,
			wantError:  "cannot continue",
		},
		{
			name:        "wait",
			raw:         `{"type":"wait","method":"","params":{},"text":"waiting","result":{},"reason":"transition"}`,
			wantStatus:  StatusWaitingUser,
			wantPending: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := openLiveDecisionService(t)
			modelCalls, toolCalls := 0, 0
			service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				modelCalls++
				return []byte(tc.raw), nil
			}
			service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				t.Fatal("generate called for live-only non-tool reply")
				return nil, nil
			}
			service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
				toolCalls++
				return nil, errors.New("unexpected tool dispatch")
			}

			session, err := service.Create(context.Background(), "ws-legal-non-tool", map[string]any{
				"text":     "summarize the task",
				"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
				"liveOnly": true,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if session.Status != tc.wantStatus || session.Error != tc.wantError {
				t.Fatalf("session status/error = %q/%q, want %q/%q", session.Status, session.Error, tc.wantStatus, tc.wantError)
			}
			if (session.Pending != nil) != tc.wantPending {
				t.Fatalf("session pending = %#v, wantPending = %v", session.Pending, tc.wantPending)
			}
			if session.Step != 1 || modelCalls != 1 || toolCalls != 0 {
				t.Fatalf("session step/model/tool calls = %d/%d/%d, want 1/1/0", session.Step, modelCalls, toolCalls)
			}
		})
	}
}

func TestLegalToolReplyDispatchesWithFullAndOmittedParams(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "full action", raw: `{"type":"tool","method":"device.observe","params":{"deviceId":"dev-1"},"text":"","result":{},"reason":""}`},
		{name: "empty object params", raw: `{"type":"tool","method":"device.observe","params":{},"text":"","result":{},"reason":""}`},
		{name: "omitted params", raw: `{"type":"tool","method":"device.observe"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := openLiveDecisionService(t)
			decisions := 0
			var dispatched []recordedToolDispatch
			service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				decisions++
				if decisions == 1 {
					return []byte(tc.raw), nil
				}
				return []byte(`{"type":"done","method":"","params":{},"text":"observed","result":{"summary":"observed"},"reason":""}`), nil
			}
			service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
				t.Fatal("generate called for live-only tool reply")
				return nil, nil
			}
			service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
				dispatched = append(dispatched, recordedToolDispatch{method: method, params: copyDispatchParams(params)})
				if method != "device.observe" {
					t.Fatalf("unexpected dispatch method %q", method)
				}
				return liveObservationResult("dev.vilox.fixture"), nil
			}

			session, err := service.Create(context.Background(), "ws-legal-tool", map[string]any{
				"text":     "observe the app",
				"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
				"liveOnly": true,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if session.Status != StatusDone {
				t.Fatalf("session status = %q, want done", session.Status)
			}
			if decisions != 2 || len(dispatched) != 1 {
				t.Fatalf("calls = %d model, %d tools; want 2 model and 1 tool", decisions, len(dispatched))
			}
			if dispatched[0].method != "device.observe" || dispatched[0].params["deviceId"] != "dev-1" || dispatched[0].params["tree"] != true {
				t.Fatalf("dispatched observe = %#v", dispatched[0])
			}
		})
	}
}

func TestLegalDisallowedToolStillFailsPolicy(t *testing.T) {
	service := openLiveDecisionService(t)
	modelCalls, toolCalls := 0, 0
	service.Decide = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		modelCalls++
		return []byte(`{"type":"tool","method":"case.list","params":{},"text":"","result":{},"reason":""}`), nil
	}
	service.Generate = func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
		t.Fatal("generate called for live-only tool reply")
		return nil, nil
	}
	service.Call = func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
		toolCalls++
		return nil, errors.New("unexpected tool dispatch")
	}

	session, err := service.Create(context.Background(), "ws-disallowed-tool", map[string]any{
		"text":     "list cases",
		"target":   map[string]any{"deviceId": "dev-1", "app": "dev.vilox.fixture"},
		"liveOnly": true,
	})
	if err == nil || err.Error() != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("Create error = %v, want AGENT_TOOL_NOT_ALLOWED", err)
	}
	if session.Status != StatusFailed || session.Error != "AGENT_TOOL_NOT_ALLOWED" {
		t.Fatalf("session status/error = %q/%q, want failed/AGENT_TOOL_NOT_ALLOWED", session.Status, session.Error)
	}
	if session.Pending != nil || modelCalls != 1 || toolCalls != 0 {
		t.Fatalf("session pending/model/tool calls = %#v/%d/%d, want nil/1/0", session.Pending, modelCalls, toolCalls)
	}
}
