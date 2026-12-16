package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// agentCheck is the only model judgment in execution. It reviews the current
// settled frame against the author's expectation and is reported as such.
func (o *Orchestrator) agentCheck(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if c.cell.Run().Plan().Kind == "qualify" {
		return stepOutcome{Err: errors.New("CASE_QUALIFY_MODEL_REVIEW_REQUIRED: use a regular run for explicit visual review")}
	}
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
	var observed contracts.Observation
	if _, bound := params["observations"]; bound || getString(params, "observationId") != "" {
		var err error
		refs, goal, observed, err = c.boundReviewReferences(params, expectation)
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
		if contracts.HasProtectedInput(observation.Tree) {
			assertion.Actual = "protected input"
			return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("AGENT_PROTECTED_SCREEN")}
		}
		if observation.ScreenshotRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: observation.ScreenshotRef})
		}
		observed = observation
		if observation.TreeRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: observation.TreeRef})
		}
		if len(refs) == 0 {
			assertion.Actual = "no observation evidence"
			return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("MODEL_EVIDENCE_EMPTY")}
		}
		goal = "Evaluate this fixed author expectation against the supplied CURRENT observation: " + expectation
	}
	outcome := stepOutcome{Assertion: assertion, Target: id, Observation: &observed}
	if o.Model == nil {
		assertion.Actual = "model unavailable"
		outcome.Err = errors.New("MODEL_GATEWAY_UNAVAILABLE")
		return outcome
	}
	config, err := o.Model.Start(ctx, c.workspaceID, model.VisionCapability)
	if err != nil {
		assertion.Actual = "model unavailable: " + err.Error()
		outcome.Err = err
		return outcome
	}
	notify := func() { o.publishRunUpdated(c.workspaceID, c.runID, rundir.StatusRunning, c.cellRef()) }
	span := model.ReviewSpan{OnStart: func() error {
		if err := c.cell.BeginReview(); err != nil {
			return err
		}
		notify()
		return nil
	}}
	var calls []map[string]any
	reviewCtx := model.WithCallRecorder(ctx, func(record map[string]any) {
		metadata := maps.Clone(record)
		delete(metadata, "credentialRef")
		calls = append(calls, metadata)
	})
	decision, err := o.Model.Review(reviewCtx, c.workspaceID, c.attemptID, config, refs, goal, &span)
	if !span.Started.IsZero() {
		outcome.Review, outcome.Err = c.cell.FinishReview(span.Started, span.Finished, span.Failed)
		outcome.Review.ModelCalls = calls
		notify()
		if outcome.Err != nil {
			outcome.Err = errors.Join(err, outcome.Err)
			return outcome
		}
		var rejection *model.ProviderRejection
		if errors.As(err, &rejection) {
			outcome.Review.HTTPStatus = rejection.Status
		}
	}
	if err != nil {
		assertion.Actual = "model review failed: " + err.Error()
		outcome.Err = err
		return outcome
	}
	status, _ := decision["status"].(string)
	explanation, _ := decision["publicExplanation"].(string)
	assertion.Actual = status
	if explanation != "" {
		assertion.Actual += ": " + explanation
	}
	switch status {
	case "pass":
		outcome.Value = map[string]any{"status": "pass", "obligationId": id}
	case "fail":
		outcome.Err = errors.New("ASSERTION_FAILED: " + explanation)
	default:
		outcome.Err = errors.New("ASSERTION_UNVERIFIED: " + explanation)
	}
	return outcome
}

// boundReviewReferences resolves author-selected observation ids into the
// screenshot evidence captured earlier in this attempt. A missing id is an
// author error; it never falls back to a fresh frame.
func (c *cellRun) boundReviewReferences(params map[string]any, expectation string) ([]model.ReviewReference, string, contracts.Observation, error) {
	var input contracts.AttemptAgentCheckParams
	if err := decodeOperationParams(params, &input); err != nil {
		return nil, "", contracts.Observation{}, err
	}
	if input.ObservationID != "" {
		current, err := c.agentObservation(input.ObservationID)
		if err != nil {
			return nil, "", contracts.Observation{}, err
		}
		goal := "Evaluate this fixed author expectation against the supplied CURRENT observation. " +
			"For pass or fail cite the CURRENT screenshot ref; unavailable or ambiguous evidence remains unverified. " +
			"Expectation: " + expectation
		return []model.ReviewReference{{Role: "current", EvidenceID: current.ScreenshotRef}}, goal, current, nil
	}
	current, err := c.agentObservation(input.Observations.Current.ObservationID)
	if err != nil {
		return nil, "", contracts.Observation{}, err
	}
	reference, err := c.agentObservation(input.Observations.Reference.ObservationID)
	if err != nil {
		return nil, "", contracts.Observation{}, err
	}
	roles := contracts.ExecutedAgentObservationEvidenceRoles{
		Current:   agentObservationEvidence(current),
		Reference: agentObservationEvidence(reference),
	}
	roleJSON, _ := json.Marshal(roles)
	goal := "Evaluate this fixed author expectation against the supplied CURRENT observation and REFERENCE observation from this attempt. " +
		"CURRENT is the subject and REFERENCE is the comparison. Do not infer chronology from the roles. " +
		"Engine observation windows (UTC): CURRENT " + current.StudioStart + " to " + current.StudioEnd +
		"; REFERENCE " + reference.StudioStart + " to " + reference.StudioEnd + ". " +
		"For pass or fail cite both screenshot refs; unavailable or ambiguous comparison remains unverified. " +
		"Engine-resolved observation roles: " + string(roleJSON) + ". Expectation: " + expectation
	return []model.ReviewReference{
		{Role: "current", EvidenceID: current.ScreenshotRef},
		{Role: "reference", EvidenceID: reference.ScreenshotRef},
	}, goal, current, nil
}

func (c *cellRun) agentObservation(id string) (contracts.Observation, error) {
	observation, err := c.storedObservation(id)
	if err != nil {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_UNKNOWN: " + id)
	}
	if contracts.HasProtectedInput(observation.Tree) {
		return contracts.Observation{}, errors.New("AGENT_PROTECTED_SCREEN")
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
