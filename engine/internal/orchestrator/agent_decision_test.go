package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestGoalResultIsNeverReinferredUnderTheSameOperationID(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeGoalDecision(t, w, readGoalDecision(t, r), "Finish goal")
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	params := map[string]any{"goal": "inspect fixture", "operationId": "goal-1"}
	first, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params)
	if err != nil {
		t.Fatal(err)
	}
	second, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params)
	left, _ := json.Marshal(first)
	right, _ := json.Marshal(second)
	if err != nil || !bytes.Equal(left, right) || calls.Load() != 1 {
		t.Fatal(first, second, calls.Load(), err)
	}
	if first.(contracts.GoalResult).Status != "explored" {
		t.Fatal(first)
	}
	if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", map[string]any{"goal": "another goal", "operationId": "goal-1"}); err == nil || err.Error() != "GOAL_ID_CONFLICT" {
		t.Fatal(err)
	}
	if inputs, err := o.Authority.Inputs(context.Background(), attempt.RunID); err != nil || len(inputs) != 0 {
		t.Fatal(inputs, err)
	}
}
func TestFailedGoalRequiresANewExplicitOperationAndKeepsOriginalFailure(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "fixture unavailable", 503) }))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	params := map[string]any{"goal": "inspect fixture", "operationId": "failed-1"}
	for range 2 {
		if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err == nil || err.Error() != "MODEL_PROVIDER_REJECTED" {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("failed goal was resubmitted", calls.Load())
	}
	params["operationId"] = "failed-2"
	if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err == nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
}
func TestInterruptedGoalArtifactDoesNotResumeOrDispatch(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	request := contracts.GoalRequest{OperationID: "interrupted", Goal: "inspect fixture"}
	if _, _, _, err := o.beginGoal(context.Background(), "w", attempt, request); err != nil {
		t.Fatal(err)
	}
	result, err := o.runGoal(context.Background(), "w", attempt, request)
	if err == nil || err.Error() != "GOAL_RESULT_INCOMPLETE" || len(result.Inputs) != 0 {
		t.Fatal(result, err)
	}
}
