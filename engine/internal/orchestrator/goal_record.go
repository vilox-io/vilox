package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sync"
)

// A goal is an attempt artifact. Authority remains the sole input owner;
// an incomplete goal is never resumed or inferred again under the same ID.
type goalArtifact struct {
	OwnerID   string                    `json:"ownerId"`
	AttemptID string                    `json:"attemptId"`
	HoldID    string                    `json:"holdId"`
	Request   contracts.GoalRequest     `json:"request"`
	Result    *contracts.GoalResult     `json:"result,omitempty"`
	Steps     []contracts.GoalTraceStep `json:"steps"`
}

func goalError(code string) error {
	if code == "" {
		return nil
	}
	return errors.New(code)
}

func (o *Orchestrator) beginGoal(ctx context.Context, workspace string, a contracts.Attempt, request contracts.GoalRequest) (string, int64, *contracts.GoalResult, error) {
	id := a.AttemptID + ":" + request.OperationID
	var artifact goalArtifact
	revision, err := o.Store.GetInWorkspace(ctx, "goal", id, workspace, &artifact)
	if err == nil {
		left, _ := json.Marshal(artifact.Request)
		right, _ := json.Marshal(request)
		if artifact.OwnerID != a.RunID || artifact.AttemptID != a.AttemptID || artifact.HoldID != a.HoldID || !bytes.Equal(left, right) {
			return "", 0, nil, errors.New("GOAL_ID_CONFLICT")
		}
		if artifact.Result == nil {
			return "", 0, nil, errors.New("GOAL_RESULT_INCOMPLETE")
		}
		return id, revision, artifact.Result, goalError(artifact.Result.Code)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", 0, nil, err
	}
	artifact = goalArtifact{OwnerID: a.RunID, AttemptID: a.AttemptID, HoldID: a.HoldID, Request: request, Steps: []contracts.GoalTraceStep{}}
	if err = o.Store.Batch(ctx, []store.Doc{{Kind: "goal", ID: id, Workspace: workspace, Value: artifact, CreateOnly: true}}, "goal.started", a.AttemptID, map[string]any{"operationId": request.OperationID, "runId": a.RunID}); err != nil {
		return "", 0, nil, err
	}
	return id, 1, nil, nil
}

func (o *Orchestrator) recordGoal(ctx context.Context, workspace, id string, revision *int64, a contracts.Attempt, request contracts.GoalRequest, result contracts.GoalResult, terminal bool) error {
	artifact := goalArtifact{OwnerID: a.RunID, AttemptID: a.AttemptID, HoldID: a.HoldID, Request: request, Steps: result.Steps}
	event := "goal.progress"
	status := "running"
	if terminal {
		artifact.Result = &result
		event = "goal.finished"
		status = result.Status
	}
	lockRaw, _ := o.attemptLocks.LoadOrStore(a.AttemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Attempt
	attemptRevision, err := o.Store.GetInWorkspace(ctx, "attempt", a.AttemptID, workspace, &current)
	if err != nil {
		return err
	}
	if current.SealedAt != "" {
		return errors.New("ATTEMPT_SEALED")
	}
	current.EvidenceRefs = appendUnique(current.EvidenceRefs, result.EvidenceRefs...)
	docs := []store.Doc{{Kind: "goal", ID: id, Workspace: workspace, Value: artifact, Expected: revision}, {Kind: "attempt", ID: a.AttemptID, Workspace: workspace, Value: current, Expected: &attemptRevision}}
	if err := o.Store.Batch(ctx, docs, event, a.AttemptID, map[string]any{"operationId": request.OperationID, "runId": a.RunID, "status": status, "code": result.Code, "steps": len(result.Steps)}); err != nil {
		return err
	}
	*revision++
	return nil
}
