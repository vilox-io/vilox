package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestGoalKeyRefreshesAndBindsTheActualCaptureBeforeDispatch(t *testing.T) {
	o, _, attempt, provider := liveAgentFixture(t)
	ctx := context.Background()
	original, err := o.agentObservation(ctx, "w", attempt, contracts.ObserveTree)
	if err != nil {
		t.Fatal(err)
	}
	step := contracts.GoalTraceStep{OperationID: "goal-key", Operation: "key", Params: map[string]any{"key": "Enter"}, ObservationID: original.ObsID, Portable: true}
	inputs, refs, err := o.executeGoalStep(ctx, "w", attempt, contracts.GoalRequest{Goal: "Dismiss the keyboard"}, original, &step)
	if err != nil || len(inputs) != 1 || inputs[0].Settlement != "settled_ok" || step.ObservationID == original.ObsID {
		t.Fatal(inputs, refs, step, err)
	}
	var actual contracts.Observation
	if _, err := o.Store.GetInWorkspace(ctx, "observation", step.ObservationID, "w", &actual); err != nil {
		t.Fatal(err)
	}
	commands := provider.Commands()
	if len(commands) != 1 || commands[0].Operation != "key" || commands[0].Observation.CaptureSeq != actual.CaptureSeq || commands[0].Observation.AppContext != actual.AppContext || !contains(refs, actual.TreeRef) {
		t.Fatal("key lost current capture binding", commands, actual, refs)
	}
}

func TestGoalKeyCannotDispatchWhenItsDecisionContextChanged(t *testing.T) {
	o, provider, attempt, _ := visualFixture(t, func(_ int, _ string) map[string]any { return nil })
	ctx := context.Background()
	original, err := o.agentObservation(ctx, "w", attempt, contracts.ObserveTree)
	if err != nil {
		t.Fatal(err)
	}
	provider.app.Store(true)
	step := contracts.GoalTraceStep{Operation: "key", Params: map[string]any{"key": "Enter"}, ObservationID: original.ObsID, Portable: true}
	inputs, _, err := o.executeGoalStep(ctx, "w", attempt, contracts.GoalRequest{Goal: "Dismiss the keyboard"}, original, &step)
	if err == nil || len(inputs) != 0 || provider.inputs.Load() != 0 {
		t.Fatal("key dispatched on another foreground app", inputs, err)
	}
}
