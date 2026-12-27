package task

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testObservation() *sessionEvidence {
	checked := true
	evidence := &sessionEvidence{
		SessionID: "agent_test",
		Observations: []sessionObservation{
			{
				Order:         1,
				ObservationID: "obs-native",
				Method:        "device.observe",
				HasScreenshot: true,
				Nodes: []sessionNode{
					{Ref: 1, ID: "title", Text: "订单创建成功"},
					{Ref: 2, ID: "bio", Editable: true},
					{Ref: 3, ID: "switch", Checked: &checked},
				},
			},
			{
				Order:         2,
				ObservationID: "obs-web",
				Method:        "web.observe",
				Nodes: []sessionNode{
					{Ref: 4, ID: "web-title", Text: "Web 标题"},
					{Ref: 5, ID: "web-input", Editable: true},
				},
			},
		},
		index: map[string]int{"obs-native": 0, "obs-web": 1},
	}
	return evidence
}

func checkSource(observationID, nodeRef, condition string, expected any) rawPlanCheck {
	return rawPlanCheck{ObservationID: observationID, NodeRef: json.Number(nodeRef), Condition: condition, Expected: expected}
}

func TestNormalizePlanCheckRequiresSuppliedObservation(t *testing.T) {
	_, err := normalizePlanCheck(checkSource("missing", "1", "text", "订单创建成功"), testObservation(), "p1", 0)
	if err == nil || !strings.Contains(err.Error(), "TASK_PLAN_CHECK_OBSERVATION_INVALID") {
		t.Fatalf("unknown observation: %v", err)
	}
}

func TestNormalizePlanCheckKinds(t *testing.T) {
	evidence := testObservation()
	tests := []struct {
		name    string
		source  rawPlanCheck
		wantErr string
	}{
		{"text", checkSource("obs-native", "1", "text", "订单创建成功"), ""},
		{"checked", checkSource("obs-native", "3", "checked", true), ""},
		{"integral float nodeRef", checkSource("obs-native", "1.0", "text", "订单创建成功"), ""},
		{"inputValue public editable", checkSource("obs-native", "2", "inputValue", nil), ""},
		{"visual with screenshot", checkSource("obs-native", "", "visual", "绿色对勾可见"), ""},
		{"inputValue invents expected", checkSource("obs-native", "2", "inputValue", "hello"), "TASK_PLAN_CHECK_EXPECTED_INVALID"},
		{"inputValue non-string expected", checkSource("obs-native", "2", "inputValue", true), "TASK_PLAN_CHECK_EXPECTED_INVALID"},
		{"inputValue on web rejected", checkSource("obs-web", "5", "inputValue", nil), "TASK_PLAN_CHECK_CONDITION_UNSUPPORTED"},
		{"inputValue on non-editable rejected", checkSource("obs-native", "1", "inputValue", nil), "TASK_PLAN_CHECK_CONDITION_UNSUPPORTED"},
		{"visual without screenshot rejected", checkSource("obs-web", "", "visual", "绿色对勾可见"), "TASK_PLAN_CHECK_CONDITION_UNSUPPORTED"},
		{"visual with nodeRef rejected", checkSource("obs-native", "1", "visual", "绿色对勾可见"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"visual blank expected rejected", checkSource("obs-native", "", "visual", "  "), "TASK_PLAN_CHECK_EXPECTED_INVALID"},
		{"visual non-string expected rejected", checkSource("obs-native", "", "visual", true), "TASK_PLAN_CHECK_EXPECTED_INVALID"},
		{"missing node", checkSource("obs-native", "99", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"fractional nodeRef", checkSource("obs-native", "1.5", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"sub-one nodeRef", checkSource("obs-native", "0.9", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"zero nodeRef", checkSource("obs-native", "0", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"negative nodeRef", checkSource("obs-native", "-2", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"missing nodeRef", checkSource("obs-native", "", "text", "x"), "TASK_PLAN_CHECK_TARGET_INVALID"},
		{"web checked rejected", checkSource("obs-web", "4", "checked", true), "TASK_PLAN_CHECK_CONDITION_UNSUPPORTED"},
		{"text on editable rejected", checkSource("obs-native", "2", "text", "x"), "TASK_PLAN_CHECK_CONDITION_UNSUPPORTED"},
		{"checked type rejected", checkSource("obs-native", "3", "checked", "true"), "TASK_PLAN_CHECK_EXPECTED_INVALID"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			check, err := normalizePlanCheck(test.source, evidence, "p1", 0)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("normalize: %v", err)
				}
				if check.CheckID != "p1.c1" || check.Status != "suggested" {
					t.Fatalf("candidate identity: %#v", check)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("want %s, got %v", test.wantErr, err)
			}
			if strings.Contains(err.Error(), "TASK_PLAN_MODEL_OUTPUT_INVALID") {
				t.Fatalf("imprecise error leaked: %v", err)
			}
		})
	}
}

func TestNormalizePlanCheckProjectsNodeIdentity(t *testing.T) {
	check, err := normalizePlanCheck(checkSource("obs-native", "1.0", "text", "订单创建成功"), testObservation(), "p2", 1)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if check.NodeRef != 1 {
		t.Fatalf("1.0 must normalize to integer 1, got %d", check.NodeRef)
	}
	if check.CheckID != "p2.c2" {
		t.Fatalf("candidate id: %s", check.CheckID)
	}
	if check.NodeID != "title" || check.NodeText != "订单创建成功" {
		t.Fatalf("node identity projection missing: %#v", check)
	}

	// inputValue candidates start valueless: the expected key must be
	// omitted entirely, never serialized as null.
	check, err = normalizePlanCheck(checkSource("obs-native", "2", "inputValue", ""), testObservation(), "p1", 0)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if check.Expected != nil {
		t.Fatalf("model-facing value persisted before author input: %#v", check.Expected)
	}
	if check.NodeRef != 2 || check.NodeID != "bio" {
		t.Fatalf("target identity lost: %#v", check)
	}
	raw, err := json.Marshal(check)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, exists := object["expected"]; exists {
		t.Fatalf("unconfirmed inputValue serialized a null expected: %s", raw)
	}

	// An author-entered empty string is authoritative and must round-trip.
	empty := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 2, Condition: "inputValue", Expected: "", Status: "accepted"}
	raw, err = json.Marshal(empty)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	value, exists := object["expected"]
	if !exists {
		t.Fatalf("author-entered empty string dropped: %s", raw)
	}
	if string(value) != `""` {
		t.Fatalf("expected serialized as %s instead of an empty string", value)
	}

	// visual candidates bind the observation itself, never a node.
	check, err = normalizePlanCheck(checkSource("obs-native", "", "visual", "绿色对勾可见"), testObservation(), "p1", 0)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if check.NodeRef != 0 || check.NodeID != "" || check.NodeText != "" {
		t.Fatalf("visual carries a node binding: %#v", check)
	}
	if check.Expected != "绿色对勾可见" || check.Status != "suggested" {
		t.Fatalf("candidate content: %#v", check)
	}
}

func TestResolvePlanChecksRequiresExactlyOneDecision(t *testing.T) {
	check := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 1, Condition: "text", Expected: "订单创建成功", Status: "suggested"}
	point := &Point{ID: "p1", Checks: []PlanCheck{check}}
	cases := []struct {
		name         string
		confirmation pointConfirmation
		wantErr      string
	}{
		{"missing", pointConfirmation{}, "TASK_CHECK_CONFIRMATION_REQUIRED"},
		{"both", pointConfirmation{AcceptedChecks: []string{"p1.c1"}, RejectedChecks: []string{"p1.c1"}}, "TASK_CHECK_CONFIRMATION_REQUIRED"},
		{"unknown", pointConfirmation{AcceptedChecks: []string{"p1.c1", "p1.c2"}}, "TASK_CHECK_CONFIRMATION_INVALID"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			copy := *point
			copy.Checks = append([]PlanCheck{}, point.Checks...)
			err := resolvePlanChecks(&copy, test.confirmation)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("want %s, got %v", test.wantErr, err)
			}
		})
	}
}

func TestResolvePlanChecksAcceptsAndEditsExpected(t *testing.T) {
	text := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 1, Condition: "text", Expected: "草稿文案", Status: "suggested"}
	checked := PlanCheck{CheckID: "p1.c2", ObservationID: "obs-native", NodeRef: 3, Condition: "checked", Expected: false, Status: "suggested"}
	point := &Point{ID: "p1", Checks: []PlanCheck{text, checked}}
	err := resolvePlanChecks(point, pointConfirmation{
		AcceptedChecks: []string{"p1.c1", "p1.c2"},
		CheckReviews: []checkReview{
			{CheckID: "p1.c1", Expected: "订单创建成功且按钮置灰"},
			{CheckID: "p1.c2", Expected: true},
		},
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(point.Checks) != 2 || point.Checks[0].Status != "accepted" || point.Checks[1].Status != "accepted" {
		t.Fatalf("accepted checks: %#v", point.Checks)
	}
	if point.Checks[0].Expected != "订单创建成功且按钮置灰" || point.Checks[1].Expected != true {
		t.Fatalf("reviewed expectations: %#v", point.Checks)
	}

	// inputValue expectations exist only as explicit author input through
	// checkReviews: acceptance without a review is not a confirmation.
	valueless := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 2, Condition: "inputValue", Status: "suggested"}
	valuePoint := &Point{ID: "p1", Checks: []PlanCheck{valueless}}
	if err := resolvePlanChecks(valuePoint, pointConfirmation{AcceptedChecks: []string{"p1.c1"}}); err == nil || !strings.Contains(err.Error(), "TASK_CHECK_REVIEW_REQUIRED") {
		t.Fatalf("inputValue accepted without explicit author input: %v", err)
	}
	if err := resolvePlanChecks(valuePoint, pointConfirmation{
		AcceptedChecks: []string{"p1.c1"},
		CheckReviews:   []checkReview{{CheckID: "p1.c1", Expected: "作者录入值"}},
	}); err != nil {
		t.Fatalf("reviewed inputValue rejected: %v", err)
	}
	if valuePoint.Checks[0].Status != "accepted" || valuePoint.Checks[0].Expected != "作者录入值" {
		t.Fatalf("author-entered value not applied: %#v", valuePoint.Checks[0])
	}

	// visual acceptance is the author's explicit confirmation itself: no
	// review is required, but the persisted expectation must survive.
	visual := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", Condition: "visual", Expected: "绿色对勾可见", Status: "suggested"}
	visualPoint := &Point{ID: "p1", Checks: []PlanCheck{visual}}
	if err := resolvePlanChecks(visualPoint, pointConfirmation{AcceptedChecks: []string{"p1.c1"}}); err != nil {
		t.Fatalf("visual acceptance requires no review: %v", err)
	}
	if visualPoint.Checks[0].Expected != "绿色对勾可见" {
		t.Fatalf("persisted expectation overwritten: %#v", visualPoint.Checks[0])
	}
}

func TestResolvePlanChecksRejectsInvalidReviewTypes(t *testing.T) {
	check := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 3, Condition: "checked", Expected: false, Status: "suggested"}
	point := &Point{ID: "p1", Checks: []PlanCheck{check}}
	err := resolvePlanChecks(point, pointConfirmation{
		AcceptedChecks: []string{"p1.c1"},
		CheckReviews:   []checkReview{{CheckID: "p1.c1", Expected: "true"}},
	})
	if err == nil || !strings.Contains(err.Error(), "TASK_CHECK_REVIEW_INVALID") {
		t.Fatalf("type confusion accepted: %v", err)
	}

	blank := PlanCheck{CheckID: "p1.c2", ObservationID: "obs-native", Condition: "visual", Expected: "  ", Status: "suggested"}
	point = &Point{ID: "p1", Checks: []PlanCheck{blank}}
	err = resolvePlanChecks(point, pointConfirmation{AcceptedChecks: []string{"p1.c2"}})
	if err == nil || !strings.Contains(err.Error(), "TASK_CHECK_REVIEW_INVALID") {
		t.Fatalf("blank visual expectation accepted: %v", err)
	}
}

func TestResolvePlanChecksRetainsRejectedCandidates(t *testing.T) {
	accepted := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 1, Condition: "text", Expected: "保留", Status: "suggested"}
	rejected := PlanCheck{CheckID: "p1.c2", ObservationID: "obs-native", NodeRef: 3, Condition: "checked", Expected: false, Status: "suggested"}
	point := &Point{ID: "p1", Checks: []PlanCheck{accepted, rejected}}
	err := resolvePlanChecks(point, pointConfirmation{AcceptedChecks: []string{"p1.c1"}, RejectedChecks: []string{"p1.c2"}})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(point.Checks) != 2 {
		t.Fatalf("rejected candidate physically dropped: %#v", point.Checks)
	}
	if point.Checks[0].Status != "accepted" || point.Checks[1].Status != "rejected" {
		t.Fatalf("persisted statuses: %#v", point.Checks)
	}
}

func TestResolvePlanChecksRequiresMatchingRepeatDecisions(t *testing.T) {
	decided := PlanCheck{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 1, Condition: "text", Expected: "已定", Status: "accepted"}
	rejected := PlanCheck{CheckID: "p1.c2", ObservationID: "obs-native", NodeRef: 3, Condition: "checked", Expected: false, Status: "rejected"}
	point := &Point{ID: "p1", Checks: []PlanCheck{decided, rejected}}
	// Retry of an already-applied decision set: nothing is suggested, so no
	// adjudication is required and the persisted outcomes must survive.
	err := resolvePlanChecks(point, pointConfirmation{
		AcceptedChecks: []string{"p1.c1"},
		RejectedChecks: []string{"p1.c2"},
	})
	if err != nil {
		t.Fatalf("idempotent retry rejected: %v", err)
	}
	if point.Checks[0].Status != "accepted" || point.Checks[1].Status != "rejected" {
		t.Fatalf("persisted adjudication mutated: %#v", point.Checks)
	}
	if point.Checks[0].Expected != "已定" {
		t.Fatalf("persisted expectation overwritten: %#v", point.Checks[0])
	}
	// A contradictory retry does not rewrite the persisted adjudication either.
	err = resolvePlanChecks(point, pointConfirmation{RejectedChecks: []string{"p1.c1"}})
	if err == nil || !strings.Contains(err.Error(), "TASK_CHECK_CONFIRMATION_CONFLICT") {
		t.Fatalf("expected conflicting decision to fail: %v", err)
	}
	if point.Checks[0].Status != "accepted" {
		t.Fatalf("contradictory decision mutated status: %#v", point.Checks[0])
	}
}

func TestValidateBasisAcceptsExactUserEvidenceOnly(t *testing.T) {
	input := Input{Text: "输错密码应提示密码错误且不进入首页"}
	if basis := validateBasis(&Basis{Type: "user", Ref: "提示密码错误"}, input, nil, nil); basis == nil {
		t.Fatal("verbatim substring rejected")
	}
	if basis := validateBasis(&Basis{Type: "user", Ref: "提示账号错误"}, input, nil, nil); basis != nil {
		t.Fatal("paraphrase accepted")
	}
	if basis := validateBasis(&Basis{Type: "user", Ref: "会话里的预期"}, input, nil, []string{"会话里的预期"}); basis == nil {
		t.Fatal("exploration user text rejected")
	}
	if basis := validateBasis(&Basis{Type: "requirement", Ref: "req-1"}, input, map[string]bool{"req-2": true}, nil); basis != nil {
		t.Fatal("unsupplied requirement ref accepted")
	}
}

func planModelFromJSON(t *testing.T, text string) planModel {
	t.Helper()
	var planned planModel
	if err := decodeModelJSON([]byte(text), &planned); err != nil {
		t.Fatalf("decode plan fixture: %v", err)
	}
	return planned
}

func normalizeFixture(t *testing.T, planned planModel, cases []CaseSummary) (Task, error) {
	t.Helper()
	service := &Service{}
	return service.normalizePlan(t.TempDir(), planned, Input{Text: "预期结果"}, map[string]any{}, nil, cases,
		[]DeviceSummary{{DeviceID: "dev1", Platform: "android", State: "idle"}}, map[string]bool{}, nil, testObservation())
}

func TestNormalizePlanDeduplicatesBeforeValidatingChecks(t *testing.T) {
	planned := planModelFromJSON(t, `{"title":"t","points":[
		{"text":"A","basis":{"type":"user","ref":"预期结果"},"expected":"预期结果",
		 "checks":[{"observationId":"obs-native","nodeRef":1,"condition":"text","expected":"订单创建成功"}],
		 "cases":[],"new":true},
		{"text":"A","basis":{"type":"user","ref":"预期结果"},"expected":"预期结果",
		 "checks":[{"observationId":"obs-native","nodeRef":1.5,"condition":"text","expected":"x"}],
		 "cases":[],"new":true}
	]}`)
	task, err := normalizeFixture(t, planned, nil)
	if err != nil {
		t.Fatalf("duplicate point killed the plan: %v", err)
	}
	if len(task.Points) != 1 {
		t.Fatalf("dedupe: %#v", task.Points)
	}
	if len(task.Points[0].Checks) != 1 || task.Points[0].Checks[0].NodeRef != 1 {
		t.Fatalf("kept checks: %#v", task.Points[0].Checks)
	}
}

func TestNormalizePlanRejectsChecksOnReusedCases(t *testing.T) {
	planned := planModelFromJSON(t, `{"title":"t","points":[
		{"text":"B","basis":{"type":"user","ref":"预期结果"},"expected":"预期结果",
		 "checks":[{"observationId":"obs-native","nodeRef":1,"condition":"text","expected":"订单创建成功"}],
		 "cases":["cases/existing.vilox.ts"],"new":false}
	]}`)
	_, err := normalizeFixture(t, planned, []CaseSummary{{Path: "cases/existing.vilox.ts"}})
	if err == nil || !strings.Contains(err.Error(), "TASK_PLAN_CHECK_NEW_REQUIRED") {
		t.Fatalf("checks on reused case accepted: %v", err)
	}
	// The same point without checks must pass.
	planned = planModelFromJSON(t, `{"title":"t","points":[
		{"text":"B","basis":{"type":"user","ref":"预期结果"},"expected":"预期结果",
		 "cases":["cases/existing.vilox.ts"],"new":false}
	]}`)
	if _, err := normalizeFixture(t, planned, []CaseSummary{{Path: "cases/existing.vilox.ts"}}); err != nil {
		t.Fatalf("check-free reused point rejected: %v", err)
	}

	// Points reusing existing executable cases keep their requirement
	// reference untouched: no excerpt binding, no stripping.
	hits := []SearchHit{{Source: "requirement", Ref: "req-9", Title: "订单", Snippet: "与预期无关的历史依据。"}}
	planned = planModelFromJSON(t, `{"title":"t","points":[
		{"text":"B","basis":{"type":"requirement","ref":"req-9"},"expected":"复用既有可执行用例",
		 "cases":["cases/existing.vilox.ts"],"new":false}
	]}`)
	reused, err := normalizeFixtureWithEvidence(t, planned, []CaseSummary{{Path: "cases/existing.vilox.ts"}}, hits)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if reused.Points[0].Basis == nil || reused.Points[0].Basis.Ref != "req-9" {
		t.Fatalf("reused-case basis rewritten: %#v", reused.Points[0].Basis)
	}
	if reused.Points[0].Basis.Excerpt != "" {
		t.Fatalf("reused-case basis gained an excerpt: %#v", reused.Points[0].Basis)
	}
}

func normalizeFixtureWithEvidence(t *testing.T, planned planModel, cases []CaseSummary, hits []SearchHit) (Task, error) {
	t.Helper()
	service := &Service{}
	return service.normalizePlan(t.TempDir(), planned, Input{Text: "预期结果"}, map[string]any{}, hits, cases,
		[]DeviceSummary{{DeviceID: "dev1", Platform: "android", State: "idle"}}, map[string]bool{}, nil, testObservation())
}

func TestCasePromptProjectsAcceptedChecksIntoFreshSlices(t *testing.T) {
	accepted := PlanCheck{CheckID: "p1.c1", Condition: "text", Expected: "被接受", Status: "accepted"}
	rejected := PlanCheck{CheckID: "p1.c2", Condition: "text", Expected: "被拒绝不应出现", Status: "rejected"}
	checks := []PlanCheck{accepted, rejected}
	point := Point{ID: "p1", Text: "点", Checks: checks, Cases: []string{"cases/x.vilox.ts"}}
	task := Task{ID: "task_x", Title: "t"}
	prompt := casePrompt(task, "cases/x.vilox.ts", []Point{point}, nil, nil)
	if strings.Contains(prompt, "被拒绝不应出现") {
		t.Fatal("rejected candidate projected into the case prompt")
	}
	if !strings.Contains(prompt, "被接受") {
		t.Fatal("accepted candidate missing from the case prompt")
	}
	if len(point.Checks) != 2 || point.Checks[0].CheckID != "p1.c1" || point.Checks[1].CheckID != "p1.c2" {
		t.Fatalf("shared backing array flattened in place: %#v", point.Checks)
	}
	if point.Checks[0].Expected != "被接受" || point.Checks[1].Expected != "被拒绝不应出现" {
		t.Fatalf("persisted expectations corrupted: %#v", point.Checks)
	}
}

func TestPlannedMockPointIsNotSerialized(t *testing.T) {
	mock := PlannedMock{Name: "example.test/rule", Point: "p1", Rule: map[string]any{"name": "rule"}}
	raw, err := json.Marshal(mock)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, exists := decoded["point"]; exists {
		t.Fatalf("internal point binding leaked into serialization: %s", raw)
	}
	if decoded["name"] != "example.test/rule" {
		t.Fatalf("name lost: %s", raw)
	}
}

func TestBuildSessionEvidencePrunesEmptiesAndProjectsCaptionClass(t *testing.T) {
	session := sessionRecord{
		ID:          "s1",
		WorkspaceID: "w",
		Messages:    []sessionMessage{{Role: "user", Text: "目标"}},
		Calls: []sessionCall{
			{ID: "obs1", Method: "device.observe", Status: "done", Observed: []sessionObservedNode{
				{Ref: 1, ID: "title", Text: "成功", CaptionClass: "android.widget.TextView"},
			}},
			// obs2 has no projectable nodes: the whole observation must be dropped.
			{ID: "obs2", Method: "device.observe", Status: "done", Observed: []sessionObservedNode{
				{Ref: 2},
			}},
			// Orphan action referencing the dropped observation must be filtered.
			{ID: "act1", Method: "device.act", Status: "done", Params: json.RawMessage(`{"observationId":"obs2","nodeRef":2}`)},
			{ID: "act2", Method: "device.act", Status: "done", Params: json.RawMessage(`{"observationId":"obs1","nodeRef":1}`)},
		},
	}
	evidence := buildSessionEvidence(session)
	if len(evidence.Observations) != 1 || evidence.Observations[0].ObservationID != "obs1" {
		t.Fatalf("node-less observation retained: %#v", evidence.Observations)
	}
	if evidence.Observations[0].Nodes[0].CaptionClass != "android.widget.TextView" {
		t.Fatalf("captionClass not projected: %#v", evidence.Observations[0].Nodes[0])
	}
	if len(evidence.Actions) != 1 || evidence.Actions[0].ObservationID != "obs1" {
		t.Fatalf("orphan action retained: %#v", evidence.Actions)
	}
}

func writeTaskFile(t *testing.T, root string, task Task) {
	t.Helper()
	dir := filepath.Join(root, "tasks", task.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "task.json"), append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

var errProbeStop = errors.New("PROBE_STOP")

func startProbeService(root string) *Service {
	return &Service{
		Root: func(ctx context.Context, workspace string) (string, error) { return root, nil },
		Call: func(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
			return nil, errProbeStop
		},
	}
}

func startProbe(t *testing.T, task Task, params map[string]any) error {
	t.Helper()
	root := t.TempDir()
	writeTaskFile(t, root, task)
	params["taskId"] = task.ID
	_, err := startProbeService(root).Start(context.Background(), "ws", params)
	return err
}

func probeTask() Task {
	return Task{
		ID:      "task_probe",
		Title:   "t",
		Status:  StatusPlanned,
		Devices: []string{"dev1"},
		Points: []Point{{
			ID:       "p1",
			Text:     "点",
			Basis:    &Basis{Type: "knowledge", Ref: "kb-1", Excerpt: "订单创建成功"},
			Expected: "订单创建成功",
			Cases:    []string{"cases/probe.vilox.ts"},
			New:      true,
		}},
	}
}

func TestStartRejectsNonPlannedTasks(t *testing.T) {
	for _, status := range []string{StatusRunning, StatusDone} {
		task := probeTask()
		task.Status = status
		err := startProbe(t, task, map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "TASK_ALREADY_STARTED") {
			t.Fatalf("%s task restarted: %v", status, err)
		}
	}
}

func TestStartRejectsCheckDecisionsOnChecklessPoints(t *testing.T) {
	err := startProbe(t, probeTask(), map[string]any{
		"confirmations": []any{map[string]any{
			"pointId":        "p1",
			"acceptedChecks": []any{"p1.c1"},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "TASK_CHECK_CONFIRMATION_INVALID") {
		t.Fatalf("decisions on a checkless point accepted: %v", err)
	}
}

func TestStartTrimsAuthorExpectedComparison(t *testing.T) {
	task := probeTask()
	task.Points[0].Basis = &Basis{Type: "author", Ref: "task.start.params.confirmations"}
	task.Points[0].Expected = "订单创建成功"
	err := startProbe(t, task, map[string]any{
		"confirmations": []any{map[string]any{"pointId": "p1", "expected": "  订单创建成功  "}},
	})
	if !errors.Is(err, errProbeStop) {
		t.Fatalf("trim-matched confirmation did not pass validation: %v", err)
	}
	err = startProbe(t, task, map[string]any{
		"confirmations": []any{map[string]any{"pointId": "p1", "expected": "别的预期"}},
	})
	if err == nil || !strings.Contains(err.Error(), "TASK_CONFIRMATIONS_INVALID") {
		t.Fatalf("mismatched author confirmation consumed: %v", err)
	}
}

func TestStartDoesNotRequireConfirmationForKnowledgePoints(t *testing.T) {
	err := startProbe(t, probeTask(), map[string]any{})
	if !errors.Is(err, errProbeStop) {
		t.Fatalf("knowledge point forced to supply expected text: %v", err)
	}
}

func TestStartRequiresExpectedForNewUnbackedPoints(t *testing.T) {
	task := probeTask()
	task.Points[0].Basis = nil
	err := startProbe(t, task, map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "TASK_EXPECTATION_REQUIRED") {
		t.Fatalf("new unbacked point started without confirmation: %v", err)
	}
}

func TestStartRequiresDecisionsOnlyForSuggestedCandidates(t *testing.T) {
	task := probeTask()
	task.Points[0].Checks = []PlanCheck{
		{CheckID: "p1.c1", ObservationID: "obs-native", NodeRef: 1, Condition: "text", Expected: "已定", Status: "accepted"},
		{CheckID: "p1.c2", ObservationID: "obs-native", NodeRef: 3, Condition: "checked", Expected: true, Status: "rejected"},
	}
	// Every candidate already carries a persisted adjudication: starting must
	// not demand a repeated review.
	err := startProbe(t, task, map[string]any{})
	if !errors.Is(err, errProbeStop) {
		t.Fatalf("adjudicated candidates demanded a repeat review: %v", err)
	}
	// A still-suggested candidate must demand a decision.
	task.Points[0].Checks[0].Status = "suggested"
	err = startProbe(t, task, map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "TASK_CHECK_CONFIRMATION_REQUIRED") {
		t.Fatalf("suggested candidate started without review: %v", err)
	}
}
