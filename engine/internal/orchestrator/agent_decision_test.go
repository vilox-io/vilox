package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAgentNonInputDecisionIsNeverReinferredUnderTheSameInputID(t *testing.T) {
	for _, action := range []string{"wait", "finish"} {
		t.Run(action, func(t *testing.T) {
			o, _, attempt := liveAgentAttempt(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				decision := fmt.Sprintf(`{"action":%q,"params":{},"publicExplanation":"observed fixture","evidenceRefs":[]}`, action)
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, decision)
			}))
			defer server.Close()
			configureAgentModel(t, o, "planner", server.URL)
			principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
			params := map[string]any{"goal": "inspect fixture", "inputId": "decision-1"}
			first, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params)
			if err != nil {
				t.Fatal(err)
			}
			second, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params)
			firstJSON, firstErr := json.Marshal(first)
			secondJSON, secondErr := json.Marshal(second)
			if err != nil || firstErr != nil || secondErr != nil || !bytes.Equal(firstJSON, secondJSON) || calls.Load() != 1 {
				t.Fatal("response loss changed a no-input decision into another model action", first, second, calls.Load(), err)
			}
			for _, changed := range []map[string]any{
				{"goal": "another task", "inputId": "decision-1"},
				{"goal": "inspect fixture", "inputId": "decision-1", "hints": map[string]any{"operation": "tap"}},
			} {
				if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", changed); err == nil || err.Error() != "INPUT_ID_CONFLICT" || calls.Load() != 1 {
					t.Fatal("changed authored intent reused a decision", err, calls.Load())
				}
			}
			if inputs, err := o.Authority.Inputs(context.Background(), attempt.RunID); err != nil || len(inputs) != 0 {
				t.Fatal("wait/finish fabricated native input", inputs, err)
			}
		})
	}
}

func TestAgentIncompleteInferenceRequiresANewExplicitAuthoredAction(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	configureAgentModel(t, o, "planner", server.URL)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	params := map[string]any{"goal": "inspect fixture", "inputId": "incomplete-1"}
	if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err == nil {
		t.Fatal("failed inference succeeded")
	}
	before := calls.Load()
	if before == 0 {
		t.Fatal("fixture did not reach inference")
	}
	if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err == nil || err.Error() != "MODEL_ACTION_RESULT_INCOMPLETE" || calls.Load() != before {
		t.Fatal("incomplete action silently re-inferred", err, before, calls.Load())
	}
	params["inputId"] = "incomplete-2"
	if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err == nil || calls.Load() <= before {
		t.Fatal("new explicit authored action was not distinct", err, calls.Load())
	}
	if inputs, err := o.Authority.Inputs(context.Background(), attempt.RunID); err != nil || len(inputs) != 0 {
		t.Fatal("model failure admitted native input", inputs, err)
	}
}
