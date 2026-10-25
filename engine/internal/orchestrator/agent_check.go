package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// Image-semantic checks use the vision capability and cannot become deterministic proof.
// Pixel comparisons remain a separate frozen-baseline check.visual operation.
func (o *Orchestrator) agentCheck(ctx context.Context, workspace string, w contracts.Workspace, a contracts.Attempt, params map[string]any) (contracts.CheckResult, error) {
	id, expectation := getString(params, "obligationId"), getString(params, "expectation")
	if err := contracts.Validate("AttemptAgentCheckParams", params); err != nil {
		return contracts.CheckResult{}, errors.New("AGENT_CHECK_PARAMETERS_REQUIRED")
	}
	found := false
	for _, check := range a.Checks {
		if check.ObligationID == id {
			if check.Source != "visual" || check.SourceStrength != "model-review" || check.Status != "not_run" {
				return contracts.CheckResult{}, errors.New("AGENT_CHECK_REQUIRES_FROZEN_MODEL_OBLIGATION")
			}
			found = true
		}
	}
	if !found {
		return contracts.CheckResult{}, errors.New("CHECK_NOT_FROZEN")
	}
	request := executedCheckRequest{"agent.check", params}
	assertion := captureExecutedAssertion(contracts.CheckResult{ObligationID: id, Source: "visual"}, request)
	if assertion.State != "available" {
		return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", "unverified", nil, "executed assertion is not reviewable", request)
	}
	observation, err := o.agentObservation(ctx, workspace, a, contracts.ObservePixels)
	if err != nil {
		return contracts.CheckResult{}, err
	}
	refs := nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
	config, session, err := o.agentModelCapability(ctx, workspace, a.AttemptID, "vision")
	if err != nil {
		return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", "unverified", refs, "reviewer unavailable", executedCheckRequest{"agent.check", params})
	}
	decision, err := o.Model.Review(ctx, workspace, a.AttemptID, config, session, refs, "Evaluate this fixed author expectation against the supplied current observation: "+expectation)
	status, message := "unverified", "reviewer unavailable or evidence unverified"
	if err == nil && validateAgentEvidenceRefs(decision, refs) == nil {
		cited, _ := decision["evidenceRefs"].([]any)
		if len(cited) > 0 {
			status, message = getString(decision, "status"), getString(decision, "publicExplanation")
		}
	}
	return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", status, refs, message, executedCheckRequest{"agent.check", params})
}
