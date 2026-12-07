package orchestrator

import (
	"context"
	"errors"
	"time"
)

// checkNetwork asserts that a mock rule intercepted at least one request since
// the attempt's flow window opened. The summary stream marks whether a flow
// was mock-served; the matched rule identity only lives on the flow detail.
func (o *Orchestrator) checkNetwork(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	id, rule := getString(params, "obligationId"), getString(params, "rule")
	assertion := rundirAssertion(id, "network", rule, "")
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	for {
		for _, flow := range o.Net.FlowsSince(c.device.DeviceID, c.flowStart()) {
			if !flow.Mock {
				continue
			}
			if rule == "" {
				assertion.Actual = flow.FlowID
				return stepOutcome{Assertion: assertion, Target: rule, Value: map[string]any{"status": "pass", "obligationId": id}}
			}
			detail, err := o.Net.Flow(c.workspaceID, flow.FlowID)
			if err != nil {
				continue
			}
			if detail.RuleID == rule {
				assertion.Actual = flow.FlowID
				return stepOutcome{Assertion: assertion, Target: rule, Value: map[string]any{"status": "pass", "obligationId": id}}
			}
		}
		if time.Now().After(deadline) {
			assertion.Actual = "mock rule not served"
			return stepOutcome{Assertion: assertion, Target: rule, Err: errors.New("ASSERTION_FAILED: mock rule was not served")}
		}
		select {
		case <-ctx.Done():
			return stepOutcome{Assertion: assertion, Target: rule, Err: ctx.Err()}
		case <-time.After(150 * time.Millisecond):
		}
	}
}
