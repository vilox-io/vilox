package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) goalView(artifact goalArtifact, attempt contracts.Attempt) map[string]any {
	state := "running"
	view := map[string]any{"operationId": artifact.Request.OperationID, "attemptId": artifact.AttemptID, "deviceId": attempt.DeviceID, "goal": artifact.Request.Goal, "steps": artifact.Steps}
	source := artifact.Request.DecisionSource
	if source == "" {
		source = "model"
	}
	view["decisionSource"] = source
	if artifact.Result != nil {
		state = "finished"
		view["result"] = *artifact.Result
	} else if attempt.SealedAt != "" || attempt.Lifecycle != "running" {
		state = "interrupted"
	}
	view["state"] = state
	if state == "running" {
		if pending := o.pendingGoalDecision(attempt.AttemptID, artifact.Request.OperationID); pending != nil {
			view["pending"] = pending
		}
	}
	return view
}

func (o *Orchestrator) Goal(ctx context.Context, workspace, attemptID, operationID string) (map[string]any, error) {
	var attempt contracts.Attempt
	if _, err := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
		return nil, err
	}
	var artifact goalArtifact
	if _, err := o.Store.GetInWorkspace(ctx, "goal", attemptID+":"+operationID, workspace, &artifact); err != nil {
		return nil, err
	}
	if artifact.AttemptID != attemptID || artifact.OwnerID != attempt.RunID || artifact.Request.OperationID != operationID {
		return nil, errors.New("GOAL_OWNER_MISMATCH")
	}
	view := o.goalView(artifact, attempt)
	return view, contracts.Validate("GoalView", view)
}

func (o *Orchestrator) runGoals(ctx context.Context, workspace string, run contracts.Run, attempts []contracts.Attempt) ([]map[string]any, error) {
	rows, err := o.Store.ListOwned(ctx, "goal", workspace, run.RunID)
	if err != nil {
		return nil, err
	}
	index := map[string]contracts.Attempt{}
	for _, attempt := range attempts {
		index[attempt.AttemptID] = attempt
	}
	views := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		var artifact goalArtifact
		if err := contracts.DecodeJSON(row, &artifact); err != nil {
			return nil, err
		}
		attempt, exists := index[artifact.AttemptID]
		if !exists || artifact.OwnerID != run.RunID || artifact.HoldID != attempt.HoldID {
			return nil, errors.New("GOAL_OWNER_MISMATCH")
		}
		view := o.goalView(artifact, attempt)
		if err := contracts.Validate("GoalView", view); err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}
