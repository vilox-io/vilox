package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/json"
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
	goal := "Evaluate this fixed author expectation against the supplied current observation: " + expectation
	var refs []string
	var roles *contracts.ExecutedAgentObservationEvidenceRoles
	if _, bound := params["observations"]; bound {
		var input contracts.AttemptAgentCheckParams
		if err := decodeOperationParams(params, &input); err != nil {
			return contracts.CheckResult{}, err
		}
		resolved, evidenceRefs, err := o.agentCheckObservationPair(ctx, workspace, w, a, input.Observations)
		if err != nil {
			return contracts.CheckResult{}, err
		}
		roles, refs = &resolved, evidenceRefs
		assertionParams := make(map[string]any, len(params)+1)
		for key, value := range params {
			assertionParams[key] = value
		}
		assertionParams["evidenceRoles"] = resolved
		request.params = assertionParams
		roleJSON, err := json.Marshal(resolved)
		if err != nil {
			return contracts.CheckResult{}, err
		}
		goal = "Evaluate this fixed author expectation against the supplied CURRENT observation and historical REFERENCE observation. " +
			"The reference is retained evidence from this attempt, not the current UI or input authority. " +
			"For pass or fail cite both screenshot refs; unavailable or ambiguous comparison remains unverified. " +
			"Engine-resolved observation roles: " + string(roleJSON) + ". Expectation: " + expectation
	} else if observationID := getString(params, "observationId"); observationID != "" {
		var observation contracts.Observation
		if _, err := o.Store.GetInWorkspace(ctx, "observation", observationID, workspace, &observation); err != nil {
			return contracts.CheckResult{}, err
		}
		device, err := o.Authority.Device(ctx, a.DeviceID)
		if err != nil {
			return contracts.CheckResult{}, err
		}
		if observation.ObsID != observationID || !observation.AfterSettled || observation.Origin.HoldID != a.HoldID ||
			observation.DeviceID != a.DeviceID || observation.AppContext == "" || observation.AppContext != w.Apps[device.Platform] ||
			observation.SessionID != a.SessionIDAtStart || observation.Epoch != a.EpochAtStart {
			return contracts.CheckResult{}, errors.New("AGENT_CHECK_OBSERVATION_OUT_OF_SCOPE")
		}
		resolved, _, err := o.agentCheckObservationEvidence(ctx, workspace, a, observation)
		if err != nil {
			return contracts.CheckResult{}, err
		}
		refs = []string{resolved.ScreenshotRef}
		goal = "Evaluate this fixed author expectation against the supplied settled screenshot saved by this attempt. " +
			"Cite that screenshot for your verdict. Expectation: " + expectation
	} else {
		observation, err := o.agentObservation(ctx, workspace, a, contracts.ObservePixels)
		if err != nil {
			return contracts.CheckResult{}, err
		}
		refs = nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
	}
	assertion := captureExecutedAssertion(contracts.CheckResult{ObligationID: id, Source: "visual"}, request)
	if assertion.State != "available" {
		return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", "unverified", nil, "executed assertion is not reviewable", request)
	}
	config, session, err := o.agentModelCapability(ctx, workspace, a.AttemptID, "vision")
	if err != nil {
		return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", "unverified", refs, visualReviewFailure(ctx, a.AttemptID, id, "configuration", err), request)
	}
	decision, err := o.Model.Review(ctx, workspace, a.AttemptID, config, session, refs, goal)
	status, message := "unverified", "visual review returned no evidence references (MODEL_EVIDENCE_REFS_EMPTY)"
	if err != nil {
		message = visualReviewFailure(ctx, a.AttemptID, id, "review", err)
	} else if err := validateAgentEvidenceRefs(decision, refs); err != nil {
		message = visualReviewFailure(ctx, a.AttemptID, id, "evidence", err)
	} else {
		cited, _ := decision["evidenceRefs"].([]any)
		if len(cited) > 0 {
			status, message = getString(decision, "status"), getString(decision, "publicExplanation")
			if roles != nil && (status == "pass" || status == "fail") {
				currentCited, referenceCited := false, false
				for _, ref := range cited {
					currentCited = currentCited || ref == roles.Current.ScreenshotRef
					referenceCited = referenceCited || ref == roles.Reference.ScreenshotRef
				}
				if !currentCited || !referenceCited {
					status, message = "unverified", "paired visual review did not cite both observation screenshots (MODEL_EVIDENCE_REFS_INCOMPLETE)"
				}
			}
		}
	}
	return o.recordCheckMethod(ctx, w, a, id, "visual", "model-review", "model_review", status, refs, message, request)
}

func (o *Orchestrator) agentCheckObservationPair(ctx context.Context, workspace string, w contracts.Workspace, a contracts.Attempt, pair contracts.AgentCheckObservations) (contracts.ExecutedAgentObservationEvidenceRoles, []string, error) {
	var roles contracts.ExecutedAgentObservationEvidenceRoles
	if pair.Current.ObservationID == pair.Reference.ObservationID {
		return roles, nil, errors.New("AGENT_CHECK_DISTINCT_OBSERVATIONS_REQUIRED")
	}
	var current, reference contracts.Observation
	if _, err := o.Store.GetInWorkspace(ctx, "observation", pair.Current.ObservationID, workspace, &current); err != nil {
		return roles, nil, err
	}
	if _, err := o.Store.GetInWorkspace(ctx, "observation", pair.Reference.ObservationID, workspace, &reference); err != nil {
		return roles, nil, err
	}
	if current.ObsID != pair.Current.ObservationID || reference.ObsID != pair.Reference.ObservationID || current.DeviceID != a.DeviceID {
		return roles, nil, errors.New("AGENT_CHECK_OBSERVATION_OUT_OF_SCOPE")
	}
	if err := o.Authority.ValidateCaptureRead(ctx, workspace, a.HoldID, current); err != nil {
		return roles, nil, err
	}
	device, err := o.Authority.Device(ctx, a.DeviceID)
	if err != nil {
		return roles, nil, err
	}
	hold, err := o.Authority.Hold(ctx, a.HoldID, workspace)
	if err != nil {
		return roles, nil, err
	}
	if hold.OwnerKind != "run" || hold.OwnerID != a.RunID || hold.WorkspaceID != workspace || hold.DeviceID != a.DeviceID || hold.State != "active" ||
		current.Origin.HoldID != a.HoldID || current.AppContext == "" || current.AppContext != w.Apps[device.Platform] ||
		current.SessionID != a.SessionIDAtStart || current.Epoch != a.EpochAtStart {
		return roles, nil, errors.New("AGENT_CHECK_OBSERVATION_OUT_OF_SCOPE")
	}
	// The reference is immutable history, not a current-state derivation. Its
	// original settled capture and this attempt's retained refs prove ownership;
	// no prior InputStateHash is admitted for an action or current observation.
	if !reference.AfterSettled || reference.DeviceID != current.DeviceID || reference.AppContext != current.AppContext ||
		reference.SessionID != current.SessionID || reference.Epoch != current.Epoch || reference.StudioInstanceID != current.StudioInstanceID ||
		reference.Origin != current.Origin {
		return roles, nil, errors.New("AGENT_CHECK_REFERENCE_OUT_OF_SCOPE")
	}
	if _, err := o.Store.GetInWorkspace(ctx, "attempt", a.AttemptID, workspace, &a); err != nil {
		return roles, nil, err
	}
	if a.Lifecycle != "running" || a.SealedAt != "" {
		return roles, nil, errors.New("ATTEMPT_NOT_RUNNING")
	}
	currentEvidence, currentRefs, err := o.agentCheckObservationEvidence(ctx, workspace, a, current)
	if err != nil {
		return roles, nil, err
	}
	referenceEvidence, referenceRefs, err := o.agentCheckObservationEvidence(ctx, workspace, a, reference)
	if err != nil {
		return roles, nil, err
	}
	if currentEvidence.ScreenshotRef == referenceEvidence.ScreenshotRef {
		return roles, nil, errors.New("AGENT_CHECK_DISTINCT_OBSERVATIONS_REQUIRED")
	}
	roles.Current, roles.Reference = currentEvidence, referenceEvidence
	return roles, append(currentRefs, referenceRefs...), nil
}

func (o *Orchestrator) agentCheckObservationEvidence(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation) (contracts.ExecutedAgentObservationEvidence, []string, error) {
	resolved := contracts.ExecutedAgentObservationEvidence{ObservationID: observation.ObsID, ScreenshotRef: observation.ScreenshotRef, TreeRef: observation.TreeRef}
	if !contracts.ObservationHasPixels(observation.Projection) || observation.ScreenshotRef == "" {
		return resolved, nil, errors.New("AGENT_CHECK_OBSERVATION_PIXELS_REQUIRED")
	}
	refs := nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
	for _, ref := range refs {
		if !contains(a.EvidenceRefs, ref) {
			return resolved, nil, errors.New("AGENT_CHECK_OBSERVATION_NOT_FROM_ATTEMPT")
		}
		_, item, release, err := o.Evidence.ReadModelOwned(ctx, ref, workspace)
		if err != nil {
			return resolved, nil, err
		}
		release()
		kind := "tree"
		if ref == observation.ScreenshotRef {
			kind = "screenshot"
			if observation.ContentHash == "" || observation.ContentHash != item.Hash {
				return resolved, nil, errors.New("AGENT_CHECK_OBSERVATION_SOURCE_MISMATCH")
			}
		}
		if item.Kind != kind || item.AppContext != observation.AppContext || item.CaptureSeq != observation.CaptureSeq {
			return resolved, nil, errors.New("AGENT_CHECK_OBSERVATION_SOURCE_MISMATCH")
		}
	}
	return resolved, refs, nil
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
