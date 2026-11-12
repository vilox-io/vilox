package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"errors"
	"fmt"
	"log/slog"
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
		return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", "unverified", refs, visualReviewFailure(ctx, a.AttemptID, id, "configuration", err), request)
	}
	decision, err := o.Model.Review(ctx, workspace, a.AttemptID, config, session, refs, "Evaluate this fixed author expectation against the supplied current observation: "+expectation)
	status, message := "unverified", "visual review returned no evidence references (MODEL_EVIDENCE_REFS_EMPTY)"
	if err != nil {
		message = visualReviewFailure(ctx, a.AttemptID, id, "review", err)
	} else if err := validateAgentEvidenceRefs(decision, refs); err != nil {
		message = visualReviewFailure(ctx, a.AttemptID, id, "evidence", err)
	} else {
		cited, _ := decision["evidenceRefs"].([]any)
		if len(cited) > 0 {
			status, message = getString(decision, "status"), getString(decision, "publicExplanation")
		}
	}
	return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", status, refs, message, request)
}

// Arbitrary error text can contain endpoint details or credentials. Only
// source-owned codes and the typed provider status enter logs and reports.
func visualReviewFailure(ctx context.Context, attemptID, obligationID, stage string, err error) string {
	code, httpStatus := "", 0
	var rejected *model.ProviderRejectionError
	if errors.As(err, &rejected) {
		code, httpStatus = "MODEL_PROVIDER_REJECTED", rejected.HTTPStatus
	} else {
		switch err.Error() {
		case "MODEL_GATEWAY_UNAVAILABLE", "MODEL_GATEWAY_CLOSED", "MODEL_CAPABILITY_INVALID", "MODEL_CAPABILITY_BINDING_INVALID", "MODEL_CAPABILITY_NOT_CONFIGURED",
			"MODEL_GENERATION_PROTOCOL_REQUIRED", "MODEL_CONFIG_WORKSPACE_MISMATCH", "MODEL_CONFIG_IDENTITY_MISMATCH", "MODEL_SESSION_REQUIRED",
			"MODEL_ENDPOINT_INVALID", "MODEL_PROVIDER_INVALID", "MODEL_TLS_REQUIRED", "MODEL_LOCAL_DESTINATION_REQUIRED", "MODEL_LOCAL_RESOLUTION_FAILED", "MODEL_LOCAL_RESOLUTION_ESCAPED", "MODEL_LOCAL_DIAL_TARGET_CHANGED", "MODEL_LOCAL_PEER_ESCAPED",
			"MODEL_EVIDENCE_POLICY_DENIED", "MODEL_EVIDENCE_KIND_DENIED", "MODEL_IMAGE_TOO_LARGE", "MODEL_CONTEXT_TOO_LARGE",
			"MODEL_CALLS_FORBIDDEN", "MODEL_REQUEST_FAILED", "MODEL_PROVIDER_REJECTED", "MODEL_RESPONSE_TOO_LARGE", "MODEL_RESPONSE_INVALID", "MODEL_RESPONSE_REFUSED", "MODEL_RESPONSE_INCOMPLETE", "MODEL_RESPONSE_EMPTY",
			"MODEL_OUTPUT_DEFINITION_UNSUPPORTED", "MODEL_OUTPUT_INVALID", "MODEL_OUTPUT_UNVERIFIED", "MODEL_EVIDENCE_REFS_INVALID", "MODEL_EVIDENCE_REF_OUT_OF_SCOPE":
			code = err.Error()
		}
	}
	slog.WarnContext(ctx, "visual_review_failed", "attemptId", attemptID, "obligationId", obligationID,
		"stage", stage, "code", code, "httpStatus", httpStatus)
	if code == "" {
		return "visual review failed"
	}
	if httpStatus != 0 {
		return fmt.Sprintf("visual review failed: %s (HTTP %d)", code, httpStatus)
	}
	return "visual review failed: " + code
}
