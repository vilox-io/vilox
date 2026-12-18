package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestInvalidModelReplyStaysWaitingWithoutAutomaticRetry(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantError string
		wantStep  int
	}{
		{name: "syntax error", raw: `{"type":`, wantError: "AGENT_MODEL_JSON_INVALID", wantStep: 0},
		{name: "wrong field type", raw: `{"type":"done","text":123}`, wantError: "AGENT_MODEL_FIELD_INVALID", wantStep: 0},
		{name: "unknown action type", raw: `{"type":"submit"}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
		{name: "missing action type", raw: `{}`, wantError: "AGENT_MODEL_ACTION_INVALID", wantStep: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := openLiveDecisionService(t)
			modelCalls := 0
			toolCalls := 0
			service.Decide = func(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
				modelCalls++
				return []byte(tc.raw), nil
			}
			service.Generate = func(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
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
