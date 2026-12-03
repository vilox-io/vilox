package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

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
	assertion := rundirAssertionWithModel(id, expectation)
	observation, raw, err := c.observeCombined(ctx)
	if err != nil {
		assertion.Actual = "screen unavailable"
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("SCREENSHOT_UNAVAILABLE: " + err.Error())}
	}
	if o.Model == nil {
		assertion.Actual = "model unavailable"
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("MODEL_GATEWAY_UNAVAILABLE")}
	}
	if o.Evidence == nil {
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("EVIDENCE_STORE_UNAVAILABLE")}
	}
	refs := []string{}
	if len(raw.Screenshot) != 0 {
		item, err := c.putEvidence("screenshot", raw.Screenshot)
		if err != nil {
			return stepOutcome{Assertion: assertion, Target: id, Err: err}
		}
		refs = append(refs, item.EvidenceID)
	}
	if len(observation.Tree) != 0 {
		tree, _ := json.Marshal(observation.Tree)
		item, err := c.putEvidence("tree", tree)
		if err != nil {
			return stepOutcome{Assertion: assertion, Target: id, Err: err}
		}
		refs = append(refs, item.EvidenceID)
	}
	if len(refs) == 0 {
		assertion.Actual = "no observation evidence"
		return stepOutcome{Assertion: assertion, Target: id, Err: errors.New("MODEL_EVIDENCE_EMPTY")}
	}
	config, session, err := o.agentModelCapability(ctx, c.workspaceID, c.attemptID, model.VisionCapability)
	if err != nil {
		assertion.Actual = "model unavailable: " + err.Error()
		return stepOutcome{Assertion: assertion, Target: id, Err: err}
	}
	goal := "Evaluate this fixed author expectation against the supplied current observation: " + expectation
	decision, err := o.Model.Review(ctx, c.workspaceID, c.attemptID, config, session, refs, goal)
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

func rundirAssertionWithModel(id, expected string) *rundir.Assertion {
	return &rundir.Assertion{ID: id, Kind: "model", Expected: expected, ModelJudged: true}
}
