package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func responseMessage(text string) map[string]any {
	return map[string]any{"type": "message", "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": text}}}
}

func TestResponsesUsesExplicitEndpointAndReturnsOnlyCompletedAssistantText(t *testing.T) {
	g, workspace := setupModel(t)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer local-test-key" {
			t.Error("wrong endpoint, method or authentication")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		want := map[string]any{
			"model": "configured", "store": false,
			"input": []any{map[string]any{"role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "Return JSON only."}}}, map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "Original text: 账户 9007199254740993"},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,b3JpZ2luYWw="},
			}}},
			"text": map[string]any{"format": map[string]any{"type": "json_object"}},
		}
		if !reflect.DeepEqual(body, want) {
			t.Errorf("Responses payload changed: %#v", body)
		}
		json.NewEncoder(w).Encode(map[string]any{"model": "actual-model", "status": "completed", "output": []any{
			map[string]any{"type": "reasoning", "summary": []any{}}, responseMessage(`{"value":"original"}`),
		}})
	}))
	defer server.Close()
	config := boundaryConfig(workspace, server.URL+"/v1/responses")
	config.Protocol, config.Model, config.APIKey = "openai-responses", "configured", "local-test-key"
	session := &Session{Started: time.Now()}
	result, err := g.call(context.Background(), "attempt", config, session, "Return JSON only.", "Original text: 账户 9007199254740993", []string{"b3JpZ2luYWw="})
	if err != nil || string(result) != `{"value":"original"}` || calls != 1 || session.Calls != 1 {
		t.Fatalf("%s, %v, calls=%d, session=%+v", result, err, calls, session)
	}
	events, err := g.Store.List(context.Background(), "audit", workspace)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0]), `"model":"actual-model"`) {
		t.Fatal(events, err)
	}
}

func TestResponsesDoesNotAcceptPartialRefusedToolOrInvalidStructuredResults(t *testing.T) {
	for _, test := range []struct {
		name string
		wire map[string]any
		err  string
	}{
		{"incomplete", map[string]any{"status": "incomplete", "output": []any{responseMessage(`{"value":true,"publicExplanation":"","evidenceRefs":[]}`)}}, "MODEL_RESPONSE_INCOMPLETE"},
		{"failed", map[string]any{"status": "failed", "error": map[string]any{"code": "provider_failure"}}, "MODEL_RESPONSE_INCOMPLETE"},
		{"refusal", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "refusal", "refusal": "declined"}}}}}, "MODEL_RESPONSE_REFUSED"},
		{"tool", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": "native_input", "arguments": "{}"}}}, "MODEL_RESPONSE_INVALID"},
		{"invalid-json", map[string]any{"status": "completed", "output": []any{responseMessage("not JSON")}}, "MODEL_OUTPUT_INVALID"},
		{"empty", map[string]any{"status": "completed", "output": []any{}}, "MODEL_RESPONSE_EMPTY"},
	} {
		t.Run(test.name, func(t *testing.T) {
			g, workspace := setupModel(t)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				json.NewEncoder(w).Encode(test.wire)
			}))
			defer server.Close()
			config := boundaryConfig(workspace, server.URL)
			config.Protocol = "openai-responses"
			_, err := g.Generate(context.Background(), workspace, "attempt", config, &Session{Started: time.Now()}, "AgentQuery", nil, "Read supplied evidence.")
			if err == nil || err.Error() != test.err || calls != 1 {
				t.Fatal("unexpected result or request repeated", err, calls)
			}
		})
	}
}

func TestResponsesConfigurationRequiresExplicitDecisionBinding(t *testing.T) {
	g, workspace := setupModel(t)
	connection := storedConfiguration(workspace, "responses")
	connection.Protocol, connection.Endpoint = "openai-responses", "https://example.invalid/v1/responses"
	bindings := map[string]string{"generate": "responses", "vision": "responses", "readText": "responses"}
	settings, err := g.Configure(context.Background(), workspace, connectionParams(0, []Config{connection}, bindings))
	if err != nil || !reflect.DeepEqual(settings.Bindings, bindings) {
		t.Fatal(settings, err)
	}
	if _, _, err := g.Start(context.Background(), workspace, DecideCapability); err == nil {
		t.Fatal("unassigned Responses connection became a decision source")
	}
	bindings["decide"] = "responses"
	if _, err := g.Configure(context.Background(), workspace, connectionParams(1, []Config{connection}, bindings)); err != nil {
		t.Fatal("explicit Responses decision binding was rejected", err)
	}
}
