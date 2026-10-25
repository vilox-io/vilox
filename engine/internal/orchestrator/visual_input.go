package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (o *Orchestrator) priorVisualInput(ctx context.Context, workspace string, attempt contracts.Attempt, inputID string, authored map[string]any) (contracts.NativeInput, bool, error) {
	return o.Authority.PriorInputForRequest(ctx, workspace, attempt.HoldID, attempt.AttemptID, inputID, authored)
}

func (o *Orchestrator) dispatchVisualInput(ctx context.Context, principal authz.Principal, workspace string, attempt contracts.Attempt, inputID, operation string, params map[string]any, observationID string, authored map[string]any) (contracts.NativeInput, error) {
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
	if before.Hash == "" || before.Kind != "screenshot" || after.Kind != "screenshot" || before.Hash != after.Hash {
		return errors.New("MODEL_IMAGE_CHANGED")
	}
	return nil
}
