package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// The caller has returned from the worker or exploration loop. Revocation cuts
// off future requests; draining closes handlers accepted before revocation.
func (o *Orchestrator) closeAttemptResources(ctx context.Context, workspace string, attempt contracts.Attempt) error {
	var credentialErr error
	if o.Auth == nil {
		credentialErr = errors.New("ATTEMPT_AUTHORITY_UNAVAILABLE")
	} else {
		credentialErr = o.Auth.RevokeAttempt(ctx, attempt.AttemptID, workspace)
	}
	operationErr := o.closeAttemptOps(attempt.AttemptID)
	var webErr error
	if credentialErr == nil && operationErr == nil && o.Authority.WebViews != nil {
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
	if credentialErr == nil && operationErr == nil && o.SDK != nil {
		sdkErr = o.SDK.CloseAttempt(ctx, workspace, attempt.AttemptID)
	}
	return errors.Join(credentialErr, operationErr, webErr, sdkErr)
}

func (o *Orchestrator) closeDeviceWebResources(ctx context.Context, workspace string, hold contracts.Hold) error {
	return o.Authority.CloseWebDevice(ctx, workspace, hold.OwnerID, hold.DeviceID)
}
