package orchestrator

import (
	"encoding/json"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func requireCheckResultContract(t *testing.T, value any) contracts.CheckResult {
	t.Helper()
	check, ok := value.(contracts.CheckResult)
	if !ok {
		t.Fatalf("assertion result type is %T, want contracts.CheckResult", value)
	}
	if err := contracts.Validate("CheckResult", check); err != nil {
		t.Fatalf("CheckResult rejected by contract schema: %v", err)
	}
	raw, err := json.Marshal(check)
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]any
	if err := json.Unmarshal(raw, &encoded); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"obligationId", "required", "source", "method", "status", "afterUnknownInput"} {
		if _, present := encoded[field]; !present {
			t.Errorf("encoded CheckResult missing required field %s: %s", field, raw)
		}
	}
	return check
}

func TestTypedCheckResultContractFields(t *testing.T) {
	scenarios := []struct {
		name     string
		source   string
		method   string
		strength string
		status   string
	}{
		{name: "ui", source: "ui", method: "deterministic", strength: "platform-tree", status: "pass"},
		{name: "web", source: "ui", method: "deterministic", strength: "dom-tree", status: "unverified"},
		{name: "backend", source: "backend", method: "deterministic", strength: "http-response", status: "pass"},
		{name: "value", source: "value", method: "deterministic", strength: "author-value", status: "pass"},
		{name: "visual", source: "visual", method: "deterministic", strength: "odiff", status: "pass"},
		{name: "agent", source: "visual", method: "model_review", strength: "model-review", status: "unverified"},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			c := &cellRun{}
			check := requireCheckResultContract(t, typedCheckResult(c, "obligation-"+scenario.name, scenario.source, scenario.method, scenario.strength, scenario.status))
			if check.ObligationID != "obligation-"+scenario.name || !check.Required ||
				check.Source != scenario.source || check.Method != scenario.method ||
				check.SourceStrength != scenario.strength || check.Status != scenario.status ||
				check.AfterUnknownInput {
				raw, _ := json.Marshal(check)
				t.Fatalf("unexpected CheckResult metadata: %s", raw)
			}
		})
	}
}

func TestTypedCheckResultReflectsUnsettledInput(t *testing.T) {
	c := &cellRun{}
	settled := requireCheckResultContract(t, typedCheckResult(c, "before-unknown", "ui", "deterministic", "platform-tree", "pass"))
	if settled.AfterUnknownInput {
		t.Fatal("a clean attempt must not mark the check after unknown input")
	}
	c.unsettledInput.Store(true)
	after := requireCheckResultContract(t, typedCheckResult(c, "after-unknown", "ui", "deterministic", "platform-tree", "pass"))
	if !after.AfterUnknownInput {
		t.Fatal("a check after an unsettled input must carry afterUnknownInput=true")
	}
}

func TestUIAssertionReturnsTypedCheckResult(t *testing.T) {
	c := &cellRun{}
	assertion := rundirAssertion("ui-obligation", "ui", true, "")
	passed := uiAssertionOutcome(c, assertion, "target", true, true, "visible=true", nil)
	if passed.Err != nil || passed.Unverified != "" {
		t.Fatalf("passing UI assertion returned failure state: err=%v unverified=%q", passed.Err, passed.Unverified)
	}
	check := requireCheckResultContract(t, passed.Value)
	if check.ObligationID != "ui-obligation" || check.Source != "ui" || check.Method != "deterministic" ||
		check.SourceStrength != "platform-tree" || check.Status != "pass" {
		raw, _ := json.Marshal(check)
		t.Fatalf("unexpected passing UI CheckResult: %s", raw)
	}

	unverified := uiAssertionOutcome(c, rundirAssertion("ui-unknown", "ui", true, ""), "target", false, false, "visibility unavailable", nil)
	if unverified.Err != nil || unverified.Unverified == "" {
		t.Fatalf("unknown UI facts must stay unverified: err=%v unverified=%q", unverified.Err, unverified.Unverified)
	}
	check = requireCheckResultContract(t, unverified.Value)
	if check.ObligationID != "ui-unknown" || check.Status != "unverified" {
		raw, _ := json.Marshal(check)
		t.Fatalf("unexpected unverified UI CheckResult: %s", raw)
	}
}

func TestValueCheckReturnsTypedCheckResult(t *testing.T) {
	c := &cellRun{}
	outcome := c.checkValue(map[string]any{"obligationId": "value-obligation", "actual": 1, "expected": 1})
	if outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	check := requireCheckResultContract(t, outcome.Value)
	if check.ObligationID != "value-obligation" || check.Source != "value" || check.Method != "deterministic" ||
		check.SourceStrength != "author-value" || check.Status != "pass" {
		raw, _ := json.Marshal(check)
		t.Fatalf("unexpected value CheckResult: %s", raw)
	}
}
