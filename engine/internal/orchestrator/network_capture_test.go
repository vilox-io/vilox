package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/flowmatch"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func networkTestFlow(id string, seq int64) netplane.FlowSummary {
	return netplane.FlowSummary{
		FlowID:    id,
		Seq:       seq,
		DeviceID:  "device-test",
		Method:    "POST",
		URL:       "https://api.example.com/collect?sent=1",
		Lifecycle: "closed",
	}
}

func networkTestDetail(flow netplane.FlowSummary, body string) netplane.Flow {
	return netplane.Flow{
		FlowID:         flow.FlowID,
		Seq:            flow.Seq,
		DeviceID:       flow.DeviceID,
		Method:         flow.Method,
		URL:            flow.URL,
		RequestHeaders: map[string]string{"X-Test": "yes"},
		RequestBody:    body,
		Truncated:      flow.Truncated,
		Incomplete:     flow.Incomplete,
	}
}

func networkDetailLookup(details map[string]netplane.Flow) func(string) (netplane.Flow, error) {
	return func(flowID string) (netplane.Flow, error) {
		flow, ok := details[flowID]
		if !ok {
			return netplane.Flow{}, errors.New("NOT_FOUND")
		}
		return flow, nil
	}
}

func networkAssertionResult(t *testing.T, outcome stepOutcome) map[string]any {
	t.Helper()
	result, ok := outcome.Value.(map[string]any)
	if !ok {
		t.Fatalf("outcome value is %T, expected result object", outcome.Value)
	}
	return result
}

func networkCheckStatus(t *testing.T, result map[string]any) string {
	t.Helper()
	check, ok := result["check"].(contracts.CheckResult)
	if !ok {
		t.Fatalf("check is %T, expected contracts.CheckResult", result["check"])
	}
	return check.Status
}

func TestScanNetworkFlowsKeepsTruncatedDetailCandidate(t *testing.T) {
	summary := networkTestFlow("flow-truncated", 7)
	summary.Truncated = true
	match := map[string]any{
		"host": "api.example.com",
		"body": map[string]any{"fields": map[string]any{"/event": "collect"}},
	}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{summary}, match, networkDetailLookup(map[string]netplane.Flow{
		summary.FlowID: networkTestDetail(summary, `{"event":"collect"`),
	}))
	if len(scan.Verified) != 0 {
		t.Fatalf("truncated body evidence counted as verified: %#v", scan.Verified)
	}
	if len(scan.Unverifiable) != 1 || scan.Unverifiable[0].FlowID != summary.FlowID {
		t.Fatalf("truncated body evidence disappeared instead of remaining unverifiable: %#v", scan.Unverifiable)
	}
}

func TestScanNetworkFlowsDetailLossIsWindowIncomplete(t *testing.T) {
	summary := networkTestFlow("flow-evicted-detail", 7)
	match := map[string]any{
		"host":    "api.example.com",
		"headers": map[string]any{"X-Test": "yes"},
	}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{summary}, match, networkDetailLookup(nil))
	if len(scan.Verified) != 0 || len(scan.Unverifiable) != 1 {
		t.Fatalf("detail loss must leave an unverifiable candidate, scan=%#v", scan)
	}
	if !scan.WindowIncomplete {
		t.Fatal("detail loss after summary publication is capture-window evidence loss")
	}
}

func TestScanNetworkFlowsDefiniteQueryNegativeStaysAbsentEvidence(t *testing.T) {
	summary := networkTestFlow("flow-negative", 8)
	summary.Truncated = true
	match := map[string]any{
		"host":  "api.example.com",
		"query": map[string]any{"sent": "2"},
	}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{summary}, match, networkDetailLookup(map[string]netplane.Flow{
		summary.FlowID: networkTestDetail(summary, ""),
	}))
	if len(scan.Verified) != 0 || len(scan.Unverifiable) != 0 {
		t.Fatalf("definite query mismatch must remain evidence of absence, scan=%#v", scan)
	}
}

func TestNetworkRecordingOutcomeAbsenceWithFilteredTruncatedFlowIsUnverified(t *testing.T) {
	summary := networkTestFlow("flow-truncated", 7)
	summary.Truncated = true
	match := map[string]any{
		"host": "api.example.com",
		"body": map[string]any{"fields": map[string]any{"/event": "collect"}},
	}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{summary}, match, networkDetailLookup(map[string]netplane.Flow{
		summary.FlowID: networkTestDetail(summary, `{"event":"collect"`),
	}))
	assertion := &rundir.Assertion{ID: "absence", Kind: "network"}
	outcome := networkRecordingOutcome(assertion, map[string]any{}, scan, 0)
	result := networkAssertionResult(t, outcome)
	if outcome.Unverified == "" || outcome.Err != nil {
		t.Fatalf("absence with an unverifiable candidate must be unverified, got err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}
	if status := networkCheckStatus(t, result); status != "unverified" {
		t.Fatalf("absence with an unverifiable candidate must be unverified, got %q", status)
	}
	if outcome.Assertion == nil || outcome.Assertion.Actual != "0 matching request(s)" {
		t.Fatalf("unexpected assertion record: %#v", outcome.Assertion)
	}
}

func TestNetworkPositiveOutcomeCompleteMatchPassesDespiteExtraTruncatedCandidate(t *testing.T) {
	complete := networkTestFlow("flow-complete", 9)
	truncated := networkTestFlow("flow-truncated", 10)
	truncated.Truncated = true
	match := map[string]any{
		"host": "api.example.com",
		"body": map[string]any{"fields": map[string]any{"/event": "collect"}},
	}
	details := map[string]netplane.Flow{
		complete.FlowID:  networkTestDetail(complete, `{"event":"collect"}`),
		truncated.FlowID: networkTestDetail(truncated, `{"event":"collect"`),
	}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{complete, truncated}, match, networkDetailLookup(details))
	if len(scan.Verified) != 1 || len(scan.Unverifiable) != 1 {
		t.Fatalf("expected one verified and one unverifiable match, scan=%#v", scan)
	}
	assertion := &rundir.Assertion{ID: "positive", Kind: "network"}
	outcome := networkPositiveOutcome(assertion, map[string]any{}, scan, 1)
	result := networkAssertionResult(t, outcome)
	if outcome.Err != nil || outcome.Unverified != "" {
		t.Fatalf("complete positive match must pass independently, err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}
	if status := networkCheckStatus(t, result); status != "pass" {
		t.Fatalf("complete positive match must pass independently, got %q", status)
	}
}

func TestNetworkPositiveOutcomeTruncatedCandidateBelowThresholdIsUnverified(t *testing.T) {
	truncated := networkTestFlow("flow-truncated", 10)
	truncated.Truncated = true
	match := map[string]any{"host": "api.example.com"}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{truncated}, match, nil)
	assertion := &rundir.Assertion{ID: "positive", Kind: "network"}
	outcome := networkPositiveOutcome(assertion, map[string]any{}, scan, 1)
	if outcome.Err != nil {
		t.Fatalf("unverifiable positive evidence must not become a hard failure: %v", outcome.Err)
	}
	if !strings.Contains(outcome.Unverified, "incomplete matching request") {
		t.Fatalf("expected capture-evidence unverified reason, got %q", outcome.Unverified)
	}
}

func TestNetworkRecordingOutcomeExactCountUsesVerifiedMatches(t *testing.T) {
	complete := networkTestFlow("flow-complete", 9)
	match := map[string]any{"host": "api.example.com"}
	scan := flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{complete}, match, nil)
	assertion := &rundir.Assertion{ID: "exact", Kind: "network"}
	outcome := networkRecordingOutcome(assertion, map[string]any{}, scan, 1)
	if outcome.Err != nil || outcome.Unverified != "" {
		t.Fatalf("exact count with complete evidence must pass, err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}

	truncated := networkTestFlow("flow-truncated", 10)
	truncated.Truncated = true
	scan = flowmatch.ScanNetworkFlows(context.Background(), []netplane.FlowSummary{truncated}, match, nil)
	outcome = networkRecordingOutcome(assertion, map[string]any{}, scan, 0)
	if outcome.Err != nil {
		t.Fatalf("truncated exact-count candidate must not be a false absence failure: %v", outcome.Err)
	}
	if outcome.Unverified == "" {
		t.Fatal("truncated exact-count candidate must make the recording assertion unverified")
	}
}
