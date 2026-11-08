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

func TestReasoningEffortConfigurationRoundTripsAndRejectsProtocolMismatch(t *testing.T) {
	for _, protocol := range []string{"openai-responses", "chat-completions", "anthropic-messages"} {
		for _, effort := range []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max", "invented"} {
			t.Run(protocol+"/"+effort, func(t *testing.T) {
				g, workspace := setupModel(t)
				connection := storedConfiguration(workspace, "primary")
				connection.Protocol, connection.ReasoningEffort = protocol, effort
				_, err := g.Configure(context.Background(), workspace, connectionParams(0, []Config{connection}, map[string]string{"generate": "primary"}))
				valid := effort != "invented" && !(protocol == "anthropic-messages" && (effort == "none" || effort == "minimal"))
				if (err == nil) != valid {
					t.Fatalf("unexpected configuration result: %v", err)
				}
				got, err := g.Configuration(context.Background(), workspace)
				if err != nil || valid && (len(got.Connections) != 1 || got.Connections[0].ReasoningEffort != effort) || !valid && got.Revision != 0 {
					t.Fatal("reasoning setting lost or rejected update partly saved", err)
				}
			})
		}
	}
	for _, protocol := range []string{"openai-decisions", "typesafe-systemone", "rapidocr-api"} {
		g, workspace := setupModel(t)
		connection := storedConfiguration(workspace, "other")
		connection.Protocol, connection.ReasoningEffort = protocol, "high"
		if _, err := g.Configure(context.Background(), workspace, connectionParams(0, []Config{connection}, map[string]string{})); err == nil {
			t.Fatal("reasoning was accepted by an unrelated protocol", protocol)
		}
	}
}

func TestReasoningEffortIsSentInEachProvidersNativeFormat(t *testing.T) {
	for _, protocol := range []string{"openai-responses", "chat-completions", "anthropic-messages"} {
		for _, effort := range []string{"", "high", "xhigh", "max"} {
			t.Run(protocol+"/"+effort, func(t *testing.T) {
				g, workspace := setupModel(t)
				posts := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						_, _ = w.Write([]byte(`{"id":"configured-model","max_tokens":123456}`))
						return
					}
					posts++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					want := map[string]any{}
					if effort != "" {
						switch protocol {
						case "openai-responses":
							want["reasoning"] = map[string]any{"effort": effort}
						case "chat-completions":
							want["reasoning_effort"] = effort
						case "anthropic-messages":
							want["thinking"] = map[string]any{"type": "adaptive"}
							want["output_config"] = map[string]any{"effort": effort}
						}
					}
					got := map[string]any{}
					for _, key := range []string{"reasoning", "reasoning_effort", "thinking", "output_config", "budget_tokens"} {
						if value, ok := body[key]; ok {
							got[key] = value
						}
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("wrong reasoning fields: got %#v, want %#v", got, want)
					}
					switch protocol {
					case "openai-responses":
						_ = json.NewEncoder(w).Encode(map[string]any{"model": "actual", "status": "completed", "output": []any{responseMessage(`{"value":true}`)}})
					case "anthropic-messages":
						if body["max_tokens"] != float64(123456) {
							t.Error("reasoning replaced provider output capacity")
						}
						_, _ = w.Write([]byte(`{"model":"actual","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"not the answer"},{"type":"text","text":"{\"value\":true}"}]}`))
					default:
						_, _ = w.Write([]byte(`{"model":"actual","choices":[{"finish_reason":"stop","message":{"content":"{\"value\":true}"}}]}`))
					}
				}))
				defer server.Close()
				connection := boundaryConfig(workspace, server.URL+"/v1/messages")
				connection.Protocol, connection.Model, connection.ReasoningEffort = protocol, "configured-model", effort
				out, err := g.call(context.Background(), "attempt", connection, &Session{Started: time.Now()}, "Return JSON.", "Read the evidence.", nil)
				if err != nil || string(out) != `{"value":true}` || posts != 1 {
					t.Fatal(string(out), err, posts)
				}
				events, err := g.Store.List(context.Background(), "audit", workspace)
				if err != nil || len(events) != 1 || !strings.Contains(string(events[0]), `"requestedReasoningEffort":"`+effort+`"`) {
					t.Fatal("requested effort missing from call evidence", err)
				}
			})
		}
	}
}

func TestRejectedReasoningEffortIsNeverRetriedAtLowerEffort(t *testing.T) {
	g, workspace := setupModel(t)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"unsupported reasoning effort"}}`))
	}))
	defer server.Close()
	connection := boundaryConfig(workspace, server.URL)
	connection.Protocol, connection.ReasoningEffort = "openai-responses", "high"
	_, err := g.call(context.Background(), "attempt", connection, &Session{Started: time.Now()}, "Return JSON.", "Plan.", nil)
	if err == nil || err.Error() != "MODEL_PROVIDER_REJECTED" || calls != 1 {
		t.Fatal("unsupported effort was hidden or request retried", err, calls)
	}
}
