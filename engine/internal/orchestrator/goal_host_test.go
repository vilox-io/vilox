package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func pendingGoal(t *testing.T, ctx context.Context, o *Orchestrator, attempt contracts.Attempt, operationID string) *contracts.GoalDecision {
	t.Helper()
	for {
		wake := o.Store.Wake()
		view, err := o.Goal(ctx, "w", attempt.AttemptID, operationID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		if decision, ok := view["pending"].(*contracts.GoalDecision); ok {
			return decision
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("host question not published", ctx.Err())
		}
	}
}
func hostSelection(t *testing.T, pending *contracts.GoalDecision, prefix string) []contracts.GoalAnswer {
	t.Helper()
	answers := []contracts.GoalAnswer{}
	for _, question := range pending.Questions {
		for _, choice := range question.Choices {
			if strings.HasPrefix(choice.Description, prefix) {
				answers = append(answers, contracts.GoalAnswer{Name: question.Name, Choice: choice.Value})
				break
			}
		}
	}
	if len(answers) != len(pending.Questions) {
		t.Fatal("candidate absent", prefix, pending)
	}
	return answers
}

func TestGoalHostChoosesEngineCandidatesWithoutModelAndCannotInjectTargets(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	o.Model = nil
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	request := contracts.GoalRequest{OperationID: "host", Goal: "Set account", DecisionSource: "host", Inputs: map[string]contracts.GoalInput{"account": {Text: "host supplied text", Replace: true}}, Until: []contracts.GoalCondition{{Selector: map[string]any{"id": "username"}, Condition: "text", Expected: "host supplied text"}}}
	var result contracts.GoalResult
	var failure error
	done := make(chan struct{})
	go func() { defer close(done); result, failure = o.runGoal(ctx, "w", attempt, request) }()
	t.Cleanup(func() { cancel(); <-done })
	pending := pendingGoal(t, ctx, o, attempt, request.OperationID)
	if len(pending.EvidenceRefs) != 1 || pending.ObservationID == "" {
		t.Fatal(pending)
	}
	answers := hostSelection(t, pending, "type id=\"username\"")
	if err := o.DecideGoal(ctx, "other", attempt.AttemptID, request.OperationID, pending.DecisionID, answers); err == nil {
		t.Fatal("cross-workspace answer accepted")
	}
	if err := o.DecideGoal(ctx, "w", attempt.AttemptID, request.OperationID, "stale-decision", answers); err == nil {
		t.Fatal("stale decision accepted")
	}
	if err := o.DecideGoal(ctx, "w", attempt.AttemptID, request.OperationID, pending.DecisionID, []contracts.GoalAnswer{{Name: answers[0].Name, Choice: "arbitrary target"}}); err == nil {
		t.Fatal("host injected an unauthored target")
	}
	if err := o.DecideGoal(ctx, "w", attempt.AttemptID, request.OperationID, pending.DecisionID, answers); err != nil {
		t.Fatal(err)
	}
	<-done
	if failure != nil || result.Status != "completed" || len(result.Inputs) != 1 || result.Steps[0].Params["text"] != "host supplied text" {
		t.Fatal(result, failure)
	}
	view, err := o.Goal(ctx, "w", attempt.AttemptID, request.OperationID)
	if err != nil || view["decisionSource"] != "host" || view["pending"] != nil {
		t.Fatal(view, err)
	}
	if err := o.DecideGoal(ctx, "w", attempt.AttemptID, request.OperationID, pending.DecisionID, answers); err == nil {
		t.Fatal("terminal question was answered twice")
	}
}

func TestGoalHostCancellationRemovesPendingQuestionWithoutDispatch(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	o.Model = nil
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	request := contracts.GoalRequest{OperationID: "cancel-host", Goal: "Inspect page", DecisionSource: "host"}
	var result contracts.GoalResult
	var failure error
	done := make(chan struct{})
	go func() { defer close(done); result, failure = o.runGoal(ctx, "w", attempt, request) }()
	t.Cleanup(func() { cancel(); <-done })
	pending := pendingGoal(t, ctx, o, attempt, request.OperationID)
	cancel()
	<-done
	if !errors.Is(failure, context.Canceled) || result.Status != "cancelled" || result.Code != "CANCELLED" || len(result.Inputs) != 0 {
		t.Fatal(result, failure)
	}
	if err := o.DecideGoal(context.Background(), "w", attempt.AttemptID, request.OperationID, pending.DecisionID, hostSelection(t, pending, "Finish goal")); err == nil {
		t.Fatal("cancelled goal accepted an answer")
	}
}
