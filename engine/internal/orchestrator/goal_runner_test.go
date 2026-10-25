package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestGoalUsesExactSuppliedInputAndIndependentConditionWithTreeOnlyEvidence(t *testing.T) {
	o, _, attempt, provider := liveAgentFixture(t)
	ctx := context.Background()
	seed, err := o.Authority.ActionNative(ctx, "w", attempt.HoldID, attempt.AttemptID, contracts.NativeActionRequest{OperationID: "seed", Action: "type", Selector: map[string]any{"id": "username"}, Text: "previous"})
	if err != nil || seed.Status != "succeeded" {
		t.Fatal(seed, err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeGoalDecision(t, w, readGoalDecision(t, r), "type id=\"username\"")
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	request := contracts.GoalRequest{OperationID: "exact-input", Goal: "Set supplied account name", Inputs: map[string]contracts.GoalInput{"account": {Text: "9007199254740993", Replace: true}}, Until: []contracts.GoalCondition{{Selector: map[string]any{"id": "username"}, Condition: "text", Expected: "9007199254740993"}}}
	result, err := o.runGoal(ctx, "w", attempt, request)
	if err != nil || result.Status != "completed" || result.Stage != "finished" || len(result.Inputs) != 1 || len(result.Steps) != 1 || calls.Load() != 1 {
		t.Fatal(result, err, calls.Load())
	}
	if result.Steps[0].Params["text"] != "9007199254740993" || result.Steps[0].Params["replace"] != true || !result.Steps[0].Portable || result.Steps[0].ModelRequired {
		t.Fatal(result.Steps)
	}
	for _, ref := range result.EvidenceRefs {
		var item contracts.EvidenceItem
		if _, err := o.Store.GetInWorkspace(ctx, "evidence", ref, "w", &item); err != nil || item.Kind != "tree" {
			t.Fatal("semantic goal generated pixels", item, err)
		}
	}
	var actual contracts.Observation
	if _, err := o.Store.GetInWorkspace(ctx, "observation", result.Steps[0].ObservationID, "w", &actual); err != nil {
		t.Fatal(err)
	}
	var command contracts.NativeCommand
	for _, captured := range provider.Commands() {
		if captured.RequestID == result.Inputs[0].InputID {
			command = captured
			break
		}
	}
	if command.RequestID == "" || command.Observation.CaptureSeq != actual.CaptureSeq {
		t.Fatal("trace refers to a different capture than the actual native command", command, actual)
	}
	source, values, err := compileGoalFlow(contracts.GoalSpec{Goal: request.Goal, Inputs: request.Inputs, Until: request.Until}, result)
	if err != nil || values["account"] != "9007199254740993" || !strings.Contains(source, "valueFrom") || !strings.Contains(source, "goal-check-1") || strings.Contains(source, "nodeId") || strings.Contains(source, "\"act\"") {
		t.Fatal(source, err)
	}
	var stored contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", attempt.AttemptID, &stored); err != nil {
		t.Fatal(err)
	}
	for _, ref := range result.EvidenceRefs {
		if !contains(stored.EvidenceRefs, ref) {
			t.Fatal("goal evidence was not committed to its attempt", ref)
		}
	}
	view, err := o.Goal(ctx, "w", attempt.AttemptID, request.OperationID)
	if err != nil || contracts.Validate("GoalView", view) != nil || view["state"] != "finished" {
		t.Fatal(view, err)
	}
}
func TestGoalFinishCannotOverrideAnUnmetCondition(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGoalDecision(t, w, readGoalDecision(t, r), "Finish goal")
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	result, err := o.runGoal(context.Background(), "w", attempt, contracts.GoalRequest{OperationID: "not-done", Goal: "Set name", Until: []contracts.GoalCondition{{Selector: map[string]any{"id": "username"}, Condition: "text", Expected: "required name"}}})
	if err == nil || err.Error() != "GOAL_CONDITION_NOT_MET" || result.Status != "condition_not_met" || result.Stage != "completion" || len(result.Inputs) != 0 {
		t.Fatal(result, err)
	}
}
func TestGoalDoesNotRepeatAnActionAgainstUnchangedSemanticState(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeGoalDecision(t, w, readGoalDecision(t, r), "tap id=\"login\"")
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	result, err := o.runGoal(context.Background(), "w", attempt, contracts.GoalRequest{OperationID: "no-progress", Goal: "Open login"})
	if err == nil || err.Error() != "GOAL_NO_PROGRESS" || result.Status != "no_progress" || len(result.Inputs) != 1 || calls.Load() != 2 {
		t.Fatal(result, err, calls.Load())
	}
}
func TestLargeGoalDomainSuppliesAllCandidatesInOneBatchWithoutBlindSummaries(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	var calls atomic.Int32
	seen := map[string]bool{}
	var seenMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body goalWireRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.Questions) != 3 {
			t.Errorf("got %d page questions", len(body.Questions))
		}
		answers := []any{}
		for _, q := range body.Questions {
			selected := ""
			for _, choice := range q.Choices {
				if strings.HasPrefix(choice.Value, "c") {
					seenMu.Lock()
					seen[choice.Value] = true
					seenMu.Unlock()
				}
				if choice.Value == "c598" || choice.Description == "No applicable candidate on this page" && selected == "" {
					selected = choice.Value
				}
			}
			distribution := []any{}
			for _, choice := range q.Choices {
				p := 0
				if choice.Value == selected {
					p = 1
				}
				distribution = append(distribution, map[string]any{"value": choice.Value, "probability": p})
			}
			answers = append(answers, map[string]any{"name": q.Name, "type": "choice", "choice": selected, "confidence": 1, "probabilities": distribution})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "controlled-decider", "answers": answers})
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	choices := []model.Choice{}
	for index := range 600 {
		choices = append(choices, model.Choice{Value: fmt.Sprintf("c%d", index), Description: fmt.Sprintf("actual target %d", index)})
	}
	selected, err := o.goalChoice(context.Background(), "w", attempt, contracts.Observation{}, contracts.GoalRequest{Goal: "Select actual target 598"}, publicActionHistory{}, "next", choices)
	seenMu.Lock()
	defer seenMu.Unlock()
	if err != nil || selected != "c598" || calls.Load() != 1 || len(seen) != 600 {
		t.Fatal(selected, err, calls.Load(), len(seen))
	}
}

func TestGoalObservationFailureDoesNotInventAConnectionInterruption(t *testing.T) {
	for _, test := range []struct{ name, nativeCode, status string }{
		{"transport", "NATIVE_OBSERVATION_TRANSPORT_FAILED", "interrupted"},
		{"capture", "NATIVE_OBSERVATION_BINDING_FAILED", "unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			o, provider, attempt := waitingAttempt(t)
			failure := waitingNativeError(t, test.nativeCode)
			provider.read = func(context.Context, int) error { return failure }
			result, err := o.runGoal(context.Background(), "w", attempt, contracts.GoalRequest{OperationID: test.name, Goal: "Inspect the page"})
			if err == nil || result.Status != test.status || len(result.Inputs) != 0 {
				t.Fatal(result, err)
			}
		})
	}
}

func TestGoalCancellationAndStoredResultUseTheSameCodeWithoutAnotherCall(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(started)
		<-release
	}))
	defer server.Close()
	defer close(release)
	configureAgentModel(t, o, "decide", server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := contracts.GoalRequest{OperationID: "cancel", Goal: "Open login"}
	type outcome struct {
		result contracts.GoalResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() { result, err := o.runGoal(ctx, "w", attempt, request); done <- outcome{result, err} }()
	<-started
	cancel()
	first := <-done
	if first.result.Status != "cancelled" || first.result.Code != "CANCELLED" || first.err != context.Canceled {
		t.Fatal(first)
	}
	again, err := o.runGoal(context.Background(), "w", attempt, request)
	if err == nil || err.Error() != "CANCELLED" || again.Code != first.result.Code || calls.Load() != 1 {
		t.Fatal(again, err, calls.Load())
	}
}
