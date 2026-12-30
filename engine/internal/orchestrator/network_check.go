package orchestrator

import (
	"context"
	"errors"
	"time"
)

// checkNetwork asserts that a mock rule intercepted at least one request since
// the attempt's flow window opened. Use the exact rule ID published by the
// capture plane, independent of whether the body is still cached.
func (o *Orchestrator) checkNetwork(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if o.Net == nil {
		return stepOutcome{Err: errors.New("CAPTURE_UNAVAILABLE")}
	}
	start, err := c.flowStart()
	if err != nil {
		return stepOutcome{Err: err}
	}
	id, rule := getString(params, "obligationId"), getString(params, "rule")
	assertion := rundirAssertion(id, "network", rule, "")
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	for {
		for _, flow := range o.Net.FlowsSince(c.device.DeviceID, start) {
			if !flow.Mock || rule != "" && flow.RuleID != rule {
				continue
			}
			assertion.Actual = flow.FlowID
			return stepOutcome{Assertion: assertion, Target: rule, Value: typedCheckResult(c, id, "network", "deterministic", "", "pass")}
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
