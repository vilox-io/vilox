package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/rundir"
)

// agentCheck is the only model judgment in execution. It reviews the current
// settled frame against the author's expectation and is reported as such.
func (o *Orchestrator) agentCheck(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id, expectation := getString(params, "obligationId"), getString(params, "expectation")
	if id == "" || expectation == "" {
		return stepOutcome{Err: errors.New("AGENT_CHECK_REQUIRES_EXPECTATION_AND_OBLIGATION")}
	}
	if err := contracts.Validate("AttemptAgentCheckParams", params); err != nil {
		return stepOutcome{Err: errors.New("AGENT_CHECK_PARAMETERS_REQUIRED")}
	}
	assertion := rundirAssertionWithModel(id, expectation)
	var refs []model.ReviewReference
	var goal string
	if _, bound := params["observations"]; bound || getString(params, "observationId") != "" {
		var err error
		refs, goal, err = c.boundReviewReferences(params, expectation)
		if err != nil {
			assertion.Actual = err.Error()
			return stepOutcome{Assertion: assertion, Target: id, Err: err}
		}
	} else {
		observation, _, err := c.observeCombined(ctx)
		if err != nil {
			assertion.Actual = "screen unavailable"
			return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("SCREENSHOT_UNAVAILABLE: " + err.Error())}
		}
		if observation.ScreenshotRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: observation.ScreenshotRef})
		}
		if len(observation.Tree) != 0 {
			tree, _ := json.Marshal(observation.Tree)
			item, err := c.putEvidence("tree", tree)
			if err != nil {
				return stepOutcome{Assertion: assertion, Target: id, Err: err}
			}
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: item.EvidenceID})
		}
		if len(refs) == 0 {
			assertion.Actual = "no observation evidence"
			return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("MODEL_EVIDENCE_EMPTY")}
		}
		goal = "Evaluate this fixed author expectation against the supplied CURRENT observation: " + expectation
	}
	if o.Model == nil {
		assertion.Actual = "model unavailable"
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("MODEL_GATEWAY_UNAVAILABLE")}
	}
	config, err := o.Model.Start(ctx, c.workspaceID, model.VisionCapability)
	if err != nil {
		assertion.Actual = "model unavailable: " + err.Error()
		return stepOutcome{Assertion: assertion, Target: id, Err: err}
	}
	decision, err := o.Model.Review(ctx, c.workspaceID, c.attemptID, config, refs, goal)
	if err != nil {
		assertion.Actual = "model review failed: " + err.Error()
		return stepOutcome{Assertion: assertion, Target: id, Err: err}
	}
	status, _ := decision["status"].(string)
	explanation, _ := decision["publicExplanation"].(string)
	assertion.Actual = status
	if explanation != "" {
		assertion.Actual += ": " + explanation
	}
	switch status {
	case "pass":
		return stepOutcome{Assertion: assertion, Target: id, Value: map[string]any{"status": "pass", "obligationId": id}}
	case "fail":
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("ASSERTION_FAILED: " + explanation)}
	default:
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("ASSERTION_UNVERIFIED: " + explanation)}
	}
}

// boundReviewReferences resolves author-selected observation ids into the
// screenshot evidence captured earlier in this attempt. A missing id is an
// author error; it never falls back to a fresh frame.
func (c *cellRun) boundReviewReferences(params map[string]any, expectation string) ([]model.ReviewReference, string, error) {
	var input contracts.AttemptAgentCheckParams
	if err := decodeOperationParams(params, &input); err != nil {
		return nil, "", err
	}
	if input.ObservationID != "" {
		current, err := c.agentObservation(input.ObservationID)
		if err != nil {
			return nil, "", err
		}
		goal := "Evaluate this fixed author expectation against the supplied CURRENT observation. " +
			"For pass or fail cite the CURRENT screenshot ref; unavailable or ambiguous evidence remains unverified. " +
			"Expectation: " + expectation
		return []model.ReviewReference{{Role: "current", EvidenceID: current.ScreenshotRef}}, goal, nil
	}
	current, err := c.agentObservation(input.Observations.Current.ObservationID)
	if err != nil {
		return nil, "", err
	}
	reference, err := c.agentObservation(input.Observations.Reference.ObservationID)
	if err != nil {
		return nil, "", err
	}
	roles := contracts.ExecutedAgentObservationEvidenceRoles{
		Current:   agentObservationEvidence(current),
		Reference: agentObservationEvidence(reference),
	}
	roleJSON, _ := json.Marshal(roles)
	goal := "Evaluate this fixed author expectation against the supplied CURRENT observation and earlier REFERENCE observation from this attempt. " +
		"The reference is an earlier settled frame, not the current UI. " +
		"For pass or fail cite both screenshot refs; unavailable or ambiguous comparison remains unverified. " +
		"Engine-resolved observation roles: " + string(roleJSON) + ". Expectation: " + expectation
	return []model.ReviewReference{
		{Role: "current", EvidenceID: current.ScreenshotRef},
		{Role: "reference", EvidenceID: reference.ScreenshotRef},
	}, goal, nil
}

func (c *cellRun) agentObservation(id string) (contracts.Observation, error) {
	observation, err := c.storedObservation(id)
	if err != nil {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_UNKNOWN: " + id)
	}
	if observation.ScreenshotRef == "" {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_SCREENSHOT_UNAVAILABLE: " + id)
	}
	return observation, nil
}

func agentObservationEvidence(observation contracts.Observation) contracts.ExecutedAgentObservationEvidence {
	return contracts.ExecutedAgentObservationEvidence{
		ObservationID: observation.ObsID,
		ScreenshotRef: observation.ScreenshotRef,
		TreeRef:       observation.TreeRef,
	}
}

func rundirAssertionWithModel(id, expected string) *rundir.Assertion {
	return &rundir.Assertion{ID: id, Kind: "model", Expected: expected, ModelJudged: true}
}
