package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// This is an immutable model-request/result artifact, not a native input or an
// execution owner. Incomplete inference is never run again under the same ID.
// Native effects continue to be queried from Authority before this artifact.
type agentDecisionArtifact struct {
	AttemptID   string                 `json:"attemptId"`
	HoldID      string                 `json:"holdId"`
	RequestHash string                 `json:"requestHash"`
	Decision    *contracts.ModelAction `json:"decision,omitempty"`
}

func (o *Orchestrator) beginAgentDecision(ctx context.Context, workspace string, attempt contracts.Attempt, inputID string, authored map[string]any) (string, map[string]any, error) {
	id := privacy.Hash([]byte(workspace + "\x00" + attempt.AttemptID + "\x00" + inputID))
	hash, err := o.Authority.InputRequestHash(workspace, authored)
	if err != nil {
		return "", nil, err
	}
	var artifact agentDecisionArtifact
	_, err = o.Store.GetInWorkspace(ctx, "agent_decision", id, workspace, &artifact)
	if err == nil {
		if artifact.AttemptID != attempt.AttemptID || artifact.HoldID != attempt.HoldID || artifact.RequestHash != hash {
			return "", nil, errors.New("INPUT_ID_CONFLICT")
		}
		if artifact.Decision == nil {
			return "", nil, errors.New("MODEL_ACTION_RESULT_INCOMPLETE")
		}
		pc, guard, err := o.privacyBoundary(ctx, workspace)
		if err != nil {
			return "", nil, err
		}
		result := pc.RedactValue(*artifact.Decision).(map[string]any)
		if err := o.checkPrivacyRevision(ctx, guard); err != nil {
			return "", nil, err
		}
		return id, result, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", nil, err
	}
	artifact = agentDecisionArtifact{AttemptID: attempt.AttemptID, HoldID: attempt.HoldID, RequestHash: hash}
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "agent_decision", ID: id, Workspace: workspace, CreateOnly: true, Value: artifact}}, "", "", nil); err != nil {
		return "", nil, err
	}
	return id, nil, nil
}

func (o *Orchestrator) finishAgentDecision(ctx context.Context, workspace, id string, decision map[string]any) error {
	var artifact agentDecisionArtifact
	revision, err := o.Store.GetInWorkspace(ctx, "agent_decision", id, workspace, &artifact)
	if err != nil {
		return err
	}
	if artifact.Decision != nil {
		return errors.New("MODEL_ACTION_RESULT_ALREADY_RECORDED")
	}
	var result contracts.ModelAction
	raw, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	if err := contracts.DecodeJSON(raw, &result); err != nil {
		return err
	}
	if result.Action != "wait" && result.Action != "finish" {
		return errors.New("MODEL_ACTION_INPUT_RESULT_REQUIRED")
	}
	artifact.Decision = &result
	return o.Store.Batch(ctx, []store.Doc{{Kind: "agent_decision", ID: id, Workspace: workspace, Expected: &revision, Value: artifact}}, "agent.decision", artifact.AttemptID, nil)
}

func (o *Orchestrator) priorModelInput(ctx context.Context, workspace string, attempt contracts.Attempt, inputID string, authored map[string]any) (contracts.NativeInput, bool, error) {
	return o.Authority.PriorInputForRequest(ctx, workspace, attempt.HoldID, attempt.AttemptID, inputID, authored)
}

func (o *Orchestrator) dispatchModelInput(ctx context.Context, principal authz.Principal, workspace string, attempt contracts.Attempt, inputID, operation string, params map[string]any, observationID string, authored map[string]any) (contracts.NativeInput, error) {
	actual := make(map[string]any, len(params)+2)
	for key, value := range params {
		actual[key] = value
	}
	actual["inputId"] = inputID
	actual["observationId"] = observationID
	result, err := o.op(ctx, principal, workspace, attempt.AttemptID, operation, actual, authored)
	if input, ok := result.(contracts.NativeInput); ok {
		return input, err
	}
	if err != nil {
		return contracts.NativeInput{}, err
	}
	return contracts.NativeInput{}, errors.New("MODEL_INPUT_RESULT_INVALID")
}

func (o *Orchestrator) requireSameModelImage(ctx context.Context, workspace string, original, fresh contracts.Observation) error {
	var before, after contracts.EvidenceItem
	if _, err := o.Store.GetInWorkspace(ctx, "evidence", original.ScreenshotRef, workspace, &before); err != nil {
		return err
	}
	if _, err := o.Store.GetInWorkspace(ctx, "evidence", fresh.ScreenshotRef, workspace, &after); err != nil {
		return err
	}
	if before.Hash == "" || before.Kind != "screenshot" || after.Kind != "screenshot" || before.Mask != "masked" || after.Mask != "masked" || before.Hash != after.Hash {
		return errors.New("MODEL_IMAGE_CHANGED")
	}
	return nil
}
