package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	layoutpkg "github.com/vilox-io/vilox/engine/internal/layout"
)

func layoutTestObservation(density float64, logicalW, logicalH int) contracts.Observation {
	complete := true
	physicalW := int(float64(logicalW) * density)
	physicalH := int(float64(logicalH) * density)
	tr := []any{density, float64(0), float64(0), density, float64(0), float64(0)}
	box := func(x1, y1, x2, y2 float64) []int64 {
		return []int64{int64(x1 * density), int64(y1 * density), int64(x2 * density), int64(y2 * density)}
	}
	return contracts.Observation{
		Projection:    "tree",
		TreeStructure: "hierarchical",
		TreeComplete:  &complete,
		Viewport: map[string]any{
			"physicalSize": []any{float64(physicalW), float64(physicalH)},
			"logicalSize":  []any{float64(logicalW), float64(logicalH)},
			"transform":    tr,
		},
		Tree: []contracts.UINode{{
			NodeID: "root", ID: "screen", Enabled: true, Text: "", Bounds: box(0, 0, 360, 800),
			Children: []contracts.UINode{
				{NodeID: "header", ID: "header", Enabled: true, Text: "标题", Bounds: box(16, 16, 344, 64)},
				{NodeID: "card", ID: "card", Enabled: true, Text: "广告卡片", Bounds: box(16, 80, 344, 240)},
				{NodeID: "btn", ID: "cta", Enabled: true, Text: "立即下载", Bounds: box(120, 260, 240, 308)},
				{NodeID: "small", ID: "tiny", Enabled: true, Text: "x", Bounds: box(10, 320, 22, 332)},
			},
		}},
	}
}

func runLayoutRules(t *testing.T, obs contracts.Observation, params map[string]any) layoutpkg.Evaluation {
	t.Helper()
	params["obligationId"] = "layout-test"
	req, err := layoutpkg.DecodeRequest(params)
	if err != nil {
		t.Fatalf("decodeLayoutRequest failed: %v", err)
	}
	return layoutpkg.EvaluateRules(obs, req)
}

func TestLayoutRulesDeviceIndependentAcrossDensities(t *testing.T) {
	rules := []any{
		map[string]any{"type": "inside", "selector": map[string]any{"id": "card"}, "container": map[string]any{"id": "screen"}},
		map[string]any{"type": "below", "selector": map[string]any{"id": "card"}, "other": map[string]any{"id": "header"}, "minGap": 10, "maxGap": 20},
		map[string]any{"type": "below", "selector": map[string]any{"id": "cta"}, "other": map[string]any{"id": "card"}, "minGap": 15, "maxGap": 25},
		map[string]any{"type": "aligned", "selector": map[string]any{"id": "card"}, "other": map[string]any{"id": "screen"}, "edge": "centerX", "tolerance": 1},
		map[string]any{"type": "minTouchSize", "selector": map[string]any{"id": "cta"}, "minWidth": 44, "minHeight": 44},
		map[string]any{"type": "noOverlap", "selector": map[string]any{"id": "cta"}, "others": []any{map[string]any{"id": "card"}}},
	}
	for _, density := range []float64{2, 2.625, 3, 4} {
		logicalW, logicalH := 360, 800
		result := runLayoutRules(t, layoutTestObservation(density, logicalW, logicalH), map[string]any{"rules": rules})
		if result.Err != nil {
			t.Fatalf("density %.3f should pass logical layout, got %v", density, result.Err)
		}
	}
}

func TestLayoutRulesCatchViolations(t *testing.T) {
	cases := []struct {
		name string
		rule map[string]any
	}{
		{"touch too small", map[string]any{"type": "minTouchSize", "selector": map[string]any{"id": "tiny"}, "minWidth": 44, "minHeight": 44}},
		{"inside overflow", map[string]any{"type": "inside", "selector": map[string]any{"id": "cta"}, "container": map[string]any{"id": "card"}}},
		{"below wrong direction", map[string]any{"type": "above", "selector": map[string]any{"id": "cta"}, "other": map[string]any{"id": "header"}}},
		{"missing target", map[string]any{"type": "minTouchSize", "selector": map[string]any{"id": "missing"}, "minWidth": 10}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := runLayoutRules(t, layoutTestObservation(3, 360, 800), map[string]any{"rules": []any{tc.rule}})
			if result.Err == nil {
				t.Fatalf("expected rule failure, got pass")
			}
			if len(result.Facts.FailedRules) == 0 {
				t.Fatalf("expected structured failedRules fact, got none")
			}
		})
	}
}

func TestLayoutRulesRejectUnavailableBounds(t *testing.T) {
	obs := layoutTestObservation(3, 360, 800)
	obs.Tree[0].Children[1].Bounds = []int64{0, 0, 0}
	result := runLayoutRules(t, obs, map[string]any{"rules": []any{
		map[string]any{"type": "inside", "selector": map[string]any{"id": "card"}, "container": map[string]any{"id": "screen"}},
	}})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "LAYOUT_FACT_UNAVAILABLE") {
		t.Fatalf("expected LAYOUT_FACT_UNAVAILABLE, got %v", result.Err)
	}
}

func TestLayoutSnapshotCompareAndIgnore(t *testing.T) {
	obs := layoutTestObservation(3, 360, 800)
	request := map[string]any{
		"snapshot": map[string]any{
			"id": "screen",
			"children": []any{
				map[string]any{"id": "card", "text": "广告卡片"},
			},
		},
		"ignoreSelectors": []any{map[string]any{"id": "header"}, map[string]any{"id": "cta"}, map[string]any{"id": "tiny"}},
		"compareText":     true,
	}
	params := map[string]any{
		"obligationId":    "snap",
		"snapshot":        request["snapshot"],
		"ignoreSelectors": request["ignoreSelectors"],
		"compareText":     true,
	}
	encoded, _ := json.Marshal(request["snapshot"])
	eval := layoutpkg.EvaluateSnapshot(obs, mustDecodeLayoutRequest(t, params), encoded)
	if eval.Err != nil {
		for _, diff := range eval.Facts.Differences {
			t.Logf("diff: %+v", diff)
		}
		t.Fatalf("snapshot with ignored dynamic nodes should pass, got %v", eval.Err)
	}
}

func mustDecodeLayoutRequest(t *testing.T, params map[string]any) layoutpkg.Request {
	t.Helper()
	req, err := layoutpkg.DecodeRequest(params)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestLayoutSnapshotRatioIsViewportNormalized(t *testing.T) {
	ratio := func(left, top, right, bottom float64) []any {
		return []any{left / 360, top / 800, right / 360, bottom / 800}
	}
	snapshot := map[string]any{
		"id": "screen", "bounds": []any{0.0, 0.0, 1.0, 1.0},
		"children": []any{
			map[string]any{"id": "header", "bounds": ratio(16, 16, 344, 64)},
			map[string]any{"id": "card", "bounds": ratio(16, 80, 344, 240)},
			map[string]any{"id": "cta", "bounds": ratio(120, 260, 240, 308)},
			map[string]any{"id": "tiny", "bounds": ratio(10, 320, 22, 332)},
		},
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, density := range []float64{2, 3} {
		params := map[string]any{
			"obligationId": "ratio", "snapshot": snapshot, "coordinateSpace": "ratio",
			"compareText": false, "tolerance": 0.000001,
		}
		eval := layoutpkg.EvaluateSnapshot(layoutTestObservation(density, 360, 800), mustDecodeLayoutRequest(t, params), encoded)
		if eval.Err != nil {
			for _, diff := range eval.Facts.Differences {
				t.Logf("diff: %+v", diff)
			}
			t.Fatalf("density %v ratio snapshot failed: %v", density, eval.Err)
		}
	}
}
