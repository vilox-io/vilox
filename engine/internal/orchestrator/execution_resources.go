package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// The caller has returned from the worker or exploration loop. Draining closes
// handlers accepted before attempt cleanup.
func (o *Orchestrator) closeAttemptResources(ctx context.Context, workspace string, attempt contracts.Attempt) error {
	operationErr := o.closeAttemptOps(attempt.AttemptID)
	var webErr error
	if operationErr == nil && o.Authority.WebViews != nil {
		inputs, readErr := o.Authority.Inputs(ctx, attempt.RunID)
		webErr = readErr
		refs := []string{}
		if readErr == nil {
			for _, input := range inputs {
				if input.AttemptID != attempt.AttemptID || input.Settlement != "settled_ok" || (input.Operation != "web.click" && input.Operation != "web.fill" && input.Operation != "web.scroll") {
					continue
				}
				ref, err := o.Authority.WebViews.EvidenceForInput(ctx, workspace, input.InputID)
				if err != nil {
					webErr = errors.Join(webErr, err)
				} else {
					refs = append(refs, ref)
				}
			}
			if webErr == nil {
				webErr = o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, refs)
			}
			if webErr == nil {
				webErr = o.Authority.WebViews.CloseAttempt(ctx, workspace, attempt.AttemptID)
			}
		}
	}
	var sdkErr error
	if operationErr == nil && o.SDK != nil {
		sdkErr = o.SDK.CloseAttempt(ctx, workspace, attempt.AttemptID)
	}
	return errors.Join(operationErr, webErr, sdkErr)
}

func (o *Orchestrator) closeDeviceWebResources(ctx context.Context, workspace string, hold contracts.Hold) error {
	return o.Authority.CloseWebDevice(ctx, workspace, hold.OwnerID, hold.DeviceID)
}
