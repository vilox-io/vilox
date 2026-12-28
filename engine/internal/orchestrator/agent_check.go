package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/rundir"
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
	assertion := rundirAssertionWithModel(id, redact.RedactText(expectation))
	var refs []model.ReviewReference
	var goal string
	var observed contracts.Observation
	if _, bound := params["observations"]; bound || getString(params, "observationId") != "" {
		var err error
		refs, goal, observed, err = c.boundReviewReferences(params, expectation)
		if err != nil {
			switch errs.CodeOf(err) {
			case "AGENT_PROTECTED_SCREEN":
				return unverifiedAgentCheck(c, assertion, id, "protected input", err.Error())
			case "AGENT_OBSERVATION_SCREENSHOT_UNAVAILABLE":
				return unverifiedAgentCheck(c, assertion, id, "screenshot unavailable", err.Error())
			}
			assertion.Actual = err.Error()
			return stepOutcome{Assertion: assertion, Target: id, Err: err, SkipEvidence: true}
		}
	} else {
		started := time.Now()
		raw, err := c.readFrame(ctx, contracts.ObserveCombined, providers.CaptureOptions{})
		// Refuse protected or unclassified editable content before validation,
		// publishing, or storing any captured pixels/tree.
		if err != nil && !contracts.HasProtectedInput(raw.Tree) {
			return unverifiedAgentCheck(c, assertion, id, "screen unavailable", "SCREENSHOT_UNAVAILABLE: "+err.Error())
		}
		if reviewScreenBlocked(raw.Projection, raw.Tree, raw.TreeComplete) {
			return unverifiedAgentCheck(c, assertion, id, "protected input", "AGENT_PROTECTED_SCREEN")
		}
		observed, err = c.recordObservation(raw, started)
		if err != nil {
			return unverifiedAgentCheck(c, assertion, id, "screen unavailable", "SCREENSHOT_UNAVAILABLE: "+err.Error())
		}
		if observed.ScreenshotRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: observed.ScreenshotRef})
		}
		if observed.TreeRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: observed.TreeRef})
		}
		if len(refs) == 0 {
			return unverifiedAgentCheck(c, assertion, id, "no observation evidence", "MODEL_EVIDENCE_EMPTY")
		}
		goal = "Evaluate this fixed author expectation against the supplied CURRENT observation: " + expectation
	}
	outcome := stepOutcome{Assertion: assertion, Target: id, Observation: &observed}
	reference := getString(params, "reference")
	state := o.fileRunState(c.runID)
	creating := false
	if reference != "" {
		var err error
		refs, err = c.prepareReference(ctx, &outcome, params, refs)
		if err != nil {
			outcome.Err = err
			return outcome
		}
		if len(outcome.ReferencePixels) == 0 {
			creating = params["requireExisting"] != true && state != nil && state.referenceDeviceID != "" && state.referenceDeviceID == c.device.DeviceID
			if !creating {
				assertion.Actual = "Reference unavailable. No visual comparison performed."
				outcome.Unverified = "CASE_REFERENCE_MISSING: " + reference
				outcome.Value = agentCheckResult(c, id, "unverified", nil)
				return outcome
			}
			goal = "This is first-time reference authoring. No prior image exists. Judge only independently verifiable requirements. Require a clearly identifiable target, loaded screen, no interfering overlay, error or placeholder. If correctness needs a missing reference image, return unverified. Expectation: " + expectation
		}
	}
	if o.Model == nil {
		assertion.Actual = "model unavailable"
		outcome.Unverified = "MODEL_GATEWAY_UNAVAILABLE"
		outcome.Value = typedCheckResult(c, id, "visual", "model_review", "model-review", "unverified")
		return outcome
	}
	config, err := o.Model.Start(ctx, c.workspaceID, model.VisionCapability)
	if err != nil {
		assertion.Actual = "model unavailable: " + err.Error()
		outcome.Unverified = modelUnavailableCode(err)
		outcome.Value = typedCheckResult(c, id, "visual", "model_review", "model-review", "unverified")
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
	var decision map[string]any
	var details contracts.VisualReviewDetails
	if len(outcome.ReferencePixels) > 0 {
		var cache *model.CaptionCache
		if state != nil {
			cache = &state.captions
		}
		decision, err = o.Model.Assess(reviewCtx, c.workspaceID, c.attemptID, config, refs, expectation, cache, &span, &details)
	} else {
		decision, err = o.Model.Review(reviewCtx, c.workspaceID, c.attemptID, config, refs, goal, &span)
	}
	if !span.Started.IsZero() {
		timing, finishErr := c.cell.FinishReview(span.Started, span.Finished, span.Failed)
		outcome.Err = finishErr
		if outcome.Review != nil {
			timing.ReferenceKey = outcome.Review.ReferenceKey
			timing.ReferencePlatform = outcome.Review.ReferencePlatform
			timing.ReferenceVersion = outcome.Review.ReferenceVersion
		}
		if details.Current != "" {
			timing.Details = &details
		}
		outcome.Review = timing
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
		if code, ok := modelReviewUnavailableCode(err); ok {
			assertion.Actual = "model review unavailable: " + err.Error()
			outcome.Unverified = code
			outcome.Value = typedCheckResult(c, id, "visual", "model_review", "model-review", "unverified")
			return outcome
		}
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
	decisionRefs := decisionEvidenceRefs(decision)
	switch status {
	case "pass":
		if creating {
			err := c.createReference(ctx, outcome.Review, observed.ScreenshotRef)
			outcome.Unverified = "CASE_REFERENCE_CREATED: comparison requires a subsequent run"
			if err != nil {
				outcome.Unverified = err.Error()
			}
			outcome.Value = agentCheckResult(c, id, "unverified", decisionRefs)
			return outcome
		}
		outcome.Value = agentCheckResult(c, id, "pass", decisionRefs)
	case "fail":
		result := agentCheckResult(c, id, "fail", decisionRefs)
		outcome.Value = result
		outcome.Err = failedCheckResultError{
			err:    errors.New("ASSERTION_FAILED: " + explanation),
			result: result,
		}
	default:
		outcome.Unverified = "ASSERTION_UNVERIFIED: " + explanation
		outcome.Value = agentCheckResult(c, id, "unverified", decisionRefs)
	}
	return outcome
}

// failedCheckResultError keeps the typed failed CheckResult on the operation
// error path, so the API and Worker error envelope can carry it while
// ASSERTION_FAILED remains the canonical rejection code.
type failedCheckResultError struct {
	err    error
	result contracts.CheckResult
}

func (e failedCheckResultError) Error() string    { return e.err.Error() }
func (e failedCheckResultError) Unwrap() error    { return e.err }
func (e failedCheckResultError) OutcomeData() any { return e.result }

// No reviewable frame was admitted. A later capture would be a different
// screen whose protection status was never checked.
func unverifiedAgentCheck(c *cellRun, assertion *rundir.Assertion, target, actual, reason string) stepOutcome {
	assertion.Actual = actual
	return stepOutcome{
		Assertion:    assertion,
		Target:       target,
		Value:        typedCheckResult(c, assertion.ID, "visual", "model_review", "model-review", "unverified"),
		Unverified:   reason,
		SkipEvidence: true,
	}
}

func agentCheckResult(c *cellRun, id, status string, refs []string) contracts.CheckResult {
	value := typedCheckResult(c, id, "visual", "model_review", "model-review", status)
	if len(refs) != 0 {
		value.EvidenceRefs = append([]string(nil), refs...)
	}
	return value
}

func decisionEvidenceRefs(decision map[string]any) []string {
	var raw []any
	switch value := decision["evidenceRefs"].(type) {
	case []any:
		raw = value
	case []string:
		out := make([]string, 0, len(value))
		seen := map[string]bool{}
		for _, id := range value {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		return out
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		id, ok := item.(string)
		if ok && id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func modelUnavailableCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "MODEL_REQUEST_TIMEOUT"
	}
	if errors.Is(err, context.Canceled) {
		return "MODEL_REQUEST_CANCELED"
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return err.Error()
}

// modelReviewUnavailableCode classifies model protocol, response and
// evidence-contract failures as an unavailable review, preserving the exact
// code so callers can distinguish them without turning them into assertion
// failures or passes.
func modelReviewUnavailableCode(err error) (string, bool) {
	code := modelUnavailableCode(err)
	if code == "MODEL_REQUEST_CANCELED" || code == "MODEL_REQUEST_TIMEOUT" || strings.HasPrefix(code, "MODEL_") {
		return code, true
	}
	return "", false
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
		refs := []model.ReviewReference{{Role: "current", EvidenceID: current.ScreenshotRef}}
		if current.TreeRef != "" {
			refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: current.TreeRef})
		}
		goal := "Evaluate this fixed author expectation against the supplied CURRENT observation. " +
			"For pass or fail cite the CURRENT screenshot ref; unavailable or ambiguous evidence remains unverified. " +
			"Expectation: " + expectation
		return refs, goal, current, nil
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
	refs := []model.ReviewReference{
		{Role: "current", EvidenceID: current.ScreenshotRef},
		{Role: "reference", EvidenceID: reference.ScreenshotRef},
	}
	if current.TreeRef != "" {
		refs = append(refs, model.ReviewReference{Role: "current", EvidenceID: current.TreeRef})
	}
	if reference.TreeRef != "" {
		refs = append(refs, model.ReviewReference{Role: "reference", EvidenceID: reference.TreeRef})
	}
	return refs, goal, current, nil
}

func (c *cellRun) agentObservation(id string) (contracts.Observation, error) {
	observation, err := c.storedObservation(id)
	if err != nil {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_UNKNOWN: " + id)
	}
	if observation.ScreenshotRef == "" {
		return contracts.Observation{}, errors.New("AGENT_OBSERVATION_SCREENSHOT_UNAVAILABLE: " + id)
	}
	if reviewScreenBlocked(observation.Projection, observation.Tree, observation.TreeComplete) {
		return contracts.Observation{}, errors.New("AGENT_PROTECTED_SCREEN")
	}
	return observation, nil
}

// Only the tree captured together with these pixels can clear them for review.
// An explicitly incomplete tree can hide an editor outside the returned nodes.
func reviewScreenBlocked(projection contracts.ObservationProjection, tree []contracts.UINode, complete *bool) bool {
	return projection != contracts.ObserveCombined || len(tree) == 0 ||
		(complete != nil && !*complete) || contracts.HasProtectedInput(tree)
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
