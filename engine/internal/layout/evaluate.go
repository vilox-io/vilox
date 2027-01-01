package layout

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
)

// Layout assertions are deterministic. Native UINode.Bounds are physical
// pixels clipped to the capture viewport. viewport.transform carries
// [physical/logical on X, 0, 0, physical/logical on Y, 0, 0]. Rules evaluate
// in logical coordinates by dividing bounds by that transform; when an old
// archive lacks a valid transform we fall back to physicalSize/logicalSize,
// then to 1 (which treats equal physical and logical sizes as 1:1).

type box struct {
	Left   float64
	Top    float64
	Right  float64
	Bottom float64
}

func (b box) width() float64  { return b.Right - b.Left }
func (b box) height() float64 { return b.Bottom - b.Top }

type transform struct {
	ScaleX      float64
	ScaleY      float64
	Source      string
	PhysicalW   float64
	PhysicalH   float64
	LogicalW    float64
	LogicalH    float64
	TransformOK bool
}

func transformFromViewport(viewport map[string]any) transform {
	out := transform{ScaleX: 1, ScaleY: 1, Source: "default-1"}
	if viewport == nil {
		return out
	}
	physicalW, physicalH := ViewportPair(viewport, "physicalSize")
	logicalW, logicalH := ViewportPair(viewport, "logicalSize")
	out.PhysicalW, out.PhysicalH = float64(physicalW), float64(physicalH)
	out.LogicalW, out.LogicalH = float64(logicalW), float64(logicalH)
	if scaleX, scaleY, ok := ViewportTransform(viewport); ok {
		out.ScaleX, out.ScaleY, out.TransformOK = scaleX, scaleY, true
		out.Source = "viewport.transform"
		return out
	}
	if physicalW > 0 && physicalH > 0 && logicalW > 0 && logicalH > 0 {
		out.ScaleX = float64(physicalW) / float64(logicalW)
		out.ScaleY = float64(physicalH) / float64(logicalH)
		out.Source = "viewport.physical/logical"
		return out
	}
	if out.LogicalW <= 0 || out.LogicalH <= 0 {
		if physicalW > 0 && physicalH > 0 {
			out.LogicalW = float64(physicalW) / out.ScaleX
			out.LogicalH = float64(physicalH) / out.ScaleY
		}
	}
	return out
}

func physicalBounds(raw []int64) (box, bool) {
	if len(raw) != 4 {
		return box{}, false
	}
	out := box{Left: float64(raw[0]), Top: float64(raw[1]), Right: float64(raw[2]), Bottom: float64(raw[3])}
	if !finite(out.Left) || !finite(out.Top) || !finite(out.Right) || !finite(out.Bottom) ||
		out.Right < out.Left || out.Bottom < out.Top {
		return box{}, false
	}
	return out, true
}

func boxToCoordinates(b box, tr transform, coordinateSpace string) box {
	if coordinateSpace == "physical" {
		return b
	}
	logical := box{Left: b.Left / tr.ScaleX, Top: b.Top / tr.ScaleY, Right: b.Right / tr.ScaleX, Bottom: b.Bottom / tr.ScaleY}
	if coordinateSpace != "ratio" {
		return logical
	}
	if tr.LogicalW <= 0 || tr.LogicalH <= 0 {
		return logical
	}
	return box{
		Left: logical.Left / tr.LogicalW, Top: logical.Top / tr.LogicalH,
		Right: logical.Right / tr.LogicalW, Bottom: logical.Bottom / tr.LogicalH,
	}
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func numericInt(value any) int {
	number, ok := NumericFloat(value)
	if !ok {
		return 0
	}
	return int(math.Round(number))
}

// NumericFloat decodes a finite coordinate or scale from native and JSON inputs.
func NumericFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, finite(typed)
	case float32:
		return float64(typed), finite(float64(typed))
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil && finite(parsed)
	}
	return 0, false
}

// ViewportPair reads a physical or logical size from a native or archived viewport.
func ViewportPair(viewport map[string]any, key string) (int, int) {
	switch list := viewport[key].(type) {
	case []any:
		if len(list) < 2 {
			return 0, 0
		}
		return numericInt(list[0]), numericInt(list[1])
	case []int:
		if len(list) < 2 {
			return 0, 0
		}
		return list[0], list[1]
	case []int64:
		if len(list) < 2 {
			return 0, 0
		}
		return int(list[0]), int(list[1])
	case []float64:
		if len(list) < 2 {
			return 0, 0
		}
		return int(math.Round(list[0])), int(math.Round(list[1]))
	}
	return 0, 0
}

// ViewportTransform returns the positive X and Y scale of a captured viewport.
func ViewportTransform(viewport map[string]any) (float64, float64, bool) {
	list, ok := viewport["transform"].([]any)
	if !ok {
		switch typed := viewport["transform"].(type) {
		case []float64:
			if len(typed) >= 4 && typed[0] > 0 && typed[3] > 0 {
				return typed[0], typed[3], true
			}
		case []int:
			if len(typed) >= 4 && typed[0] > 0 && typed[3] > 0 {
				return float64(typed[0]), float64(typed[3]), true
			}
		}
		return 0, 0, false
	}
	if len(list) < 4 {
		return 0, 0, false
	}
	scaleX, okX := NumericFloat(list[0])
	scaleY, okY := NumericFloat(list[3])
	if !okX || !okY || scaleX <= 0 || scaleY <= 0 {
		return 0, 0, false
	}
	return scaleX, scaleY, true
}

type RuleFact struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Status   string         `json:"status"`
	Code     string         `json:"code,omitempty"`
	Message  string         `json:"message,omitempty"`
	Observed map[string]any `json:"observed,omitempty"`
	Expected map[string]any `json:"expected,omitempty"`
}

type Difference struct {
	Path     string `json:"path"`
	Field    string `json:"field,omitempty"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	Reason   string `json:"reason"`
}

type Facts struct {
	Mode               string         `json:"mode"`
	CoordinateSystem   string         `json:"coordinateSystem"`
	Transform          map[string]any `json:"transform"`
	PhysicalSize       []float64      `json:"physicalSize,omitempty"`
	LogicalSize        []float64      `json:"logicalSize,omitempty"`
	RenderProfile      string         `json:"renderProfile,omitempty"`
	Tolerance          float64        `json:"tolerance"`
	Rules              []RuleFact     `json:"rules,omitempty"`
	FailedRules        []RuleFact     `json:"failedRules,omitempty"`
	Differences        []Difference   `json:"differences,omitempty"`
	ExtraNodes         int            `json:"extraNodes,omitempty"`
	MissingNodes       int            `json:"missingNodes,omitempty"`
	ActualSnapshot     *SnapshotNode  `json:"actualSnapshot,omitempty"`
	ExpectedSnapshot   *SnapshotNode  `json:"expectedSnapshot,omitempty"`
	ObservationFacts   map[string]any `json:"observationFacts,omitempty"`
	UnavailableReasons []string       `json:"unavailableReasons,omitempty"`
}

type Evaluation struct {
	Facts Facts
	Err   error
}

type scope struct {
	observation contracts.Observation
	tree        []contracts.UINode
	transform   transform
}

func scopeFor(observation contracts.Observation, root any) (scope, error) {
	scoped := scope{
		observation: observation,
		tree:        observation.Tree,
		transform:   transformFromViewport(observation.Viewport),
	}
	if root == nil {
		return scoped, nil
	}
	nodes, err := resolveScopedSelector(observation, root, "root")
	if err != nil {
		return scoped, err
	}
	if len(nodes) == 0 {
		return scoped, fmt.Errorf("LAYOUT_TARGET_NOT_FOUND:root")
	}
	if len(nodes) > 1 {
		return scoped, fmt.Errorf("LAYOUT_TARGET_AMBIGUOUS:root")
	}
	subtree, ok := findSubtree(observation.Tree, nodes[0].NodeID)
	if !ok {
		return scoped, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:root.subtree")
	}
	scoped.tree = []contracts.UINode{subtree}
	scoped.observation.Tree = scoped.tree
	return scoped, nil
}

func resolveScopedSelector(observation contracts.Observation, selector any, label string) ([]contracts.UINode, error) {
	nodes, err := uiselect.ResolveComplete(observation, selector)
	if err != nil {
		return nil, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:%s:%w", label, err)
	}
	return nodes, nil
}

func resolveUniqueNode(scoped scope, selector any, label string) (contracts.UINode, error) {
	nodes, err := resolveScopedSelector(scoped.observation, selector, label)
	if err != nil {
		return contracts.UINode{}, err
	}
	if len(nodes) == 0 {
		return contracts.UINode{}, fmt.Errorf("LAYOUT_TARGET_NOT_FOUND:%s", label)
	}
	if len(nodes) > 1 {
		return contracts.UINode{}, fmt.Errorf("LAYOUT_TARGET_AMBIGUOUS:%s:%d", label, len(nodes))
	}
	return nodes[0], nil
}

func findSubtree(nodes []contracts.UINode, nodeID string) (contracts.UINode, bool) {
	for _, node := range nodes {
		if node.NodeID == nodeID {
			return node, true
		}
		if child, ok := findSubtree(node.Children, nodeID); ok {
			return child, true
		}
	}
	return contracts.UINode{}, false
}

func boxForNode(node contracts.UINode, scoped scope, coordinateSpace string) (box, error) {
	out, ok := physicalBounds(node.Bounds)
	if !ok {
		return box{}, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:bounds:%s", node.NodeID)
	}
	return boxToCoordinates(out, scoped.transform, coordinateSpace), nil
}

func ruleIdentifier(rule RuleRequest, index int) string {
	if strings.TrimSpace(rule.ID) != "" {
		return strings.ReplaceAll(strings.TrimSpace(rule.ID), ":", "_")
	}
	return fmt.Sprintf("%s-%d", rule.Type, index+1)
}

func ruleFailure(ruleID, detail string) error {
	return fmt.Errorf("LAYOUT_RULE_FAILED:%s:%s", ruleID, detail)
}

func boxExpected(out box) map[string]any {
	return map[string]any{"left": out.Left, "top": out.Top, "right": out.Right, "bottom": out.Bottom, "width": out.width(), "height": out.height()}
}

func ruleTolerance(rule RuleRequest, fallback float64) float64 {
	if rule.Tolerance != nil {
		return *rule.Tolerance
	}
	return fallback
}

func EvaluateRules(observation contracts.Observation, request Request) Evaluation {
	scoped, err := scopeFor(observation, request.Root)
	facts := Facts{
		Mode:             "rules",
		CoordinateSystem: "logical",
		Transform:        transformFacts(scoped.transform),
		PhysicalSize:     []float64{scoped.transform.PhysicalW, scoped.transform.PhysicalH},
		LogicalSize:      []float64{scoped.transform.LogicalW, scoped.transform.LogicalH},
		Tolerance:        request.Tolerance,
	}
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return Evaluation{Facts: facts, Err: err}
	}
	var firstErr error
	for index, rule := range request.Rules {
		id := ruleIdentifier(rule, index)
		fact := RuleFact{ID: id, Type: rule.Type, Status: "pass"}
		ruleErr, observed, expected := evaluateRule(scoped, request, rule, id)
		fact.Observed, fact.Expected = observed, expected
		if ruleErr != nil {
			fact.Status = "fail"
			fact.Code = codeOf(ruleErr)
			fact.Message = ruleErr.Error()
			if firstErr == nil {
				firstErr = ruleErr
			}
			facts.FailedRules = append(facts.FailedRules, fact)
		}
		facts.Rules = append(facts.Rules, fact)
	}
	return Evaluation{Facts: facts, Err: firstErr}
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if end := strings.IndexByte(text, ':'); end > 0 {
		return text[:end]
	}
	return text
}

func transformFacts(tr transform) map[string]any {
	return map[string]any{
		"scaleX": tr.ScaleX, "scaleY": tr.ScaleY, "source": tr.Source,
		"physicalSize": []float64{tr.PhysicalW, tr.PhysicalH}, "logicalSize": []float64{tr.LogicalW, tr.LogicalH},
		"boundsUnit": "physical-pixels", "ruleCoordinateSystem": "logical",
	}
}

func evaluateRule(scoped scope, request Request, rule RuleRequest, id string) (error, map[string]any, map[string]any) {
	switch rule.Type {
	case "inside":
		child, err := resolveUniqueNode(scoped, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		container, err := resolveUniqueNode(scoped, rule.Container, id+".container")
		if err != nil {
			return err, nil, nil
		}
		childBox, err := boxForNode(child, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		containerBox, err := boxForNode(container, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		padding := rule.Padding
		if padding == nil {
			padding = &Padding{}
		}
		allowed := box{Left: containerBox.Left + padding.Left, Top: containerBox.Top + padding.Top, Right: containerBox.Right - padding.Right, Bottom: containerBox.Bottom - padding.Bottom}
		const eps = 1e-6
		inside := childBox.Left+eps >= allowed.Left && childBox.Top+eps >= allowed.Top && childBox.Right-eps <= allowed.Right && childBox.Bottom-eps <= allowed.Bottom
		observed := map[string]any{"selector": boxExpected(childBox), "container": boxExpected(containerBox), "padding": map[string]any{"left": padding.Left, "right": padding.Right, "top": padding.Top, "bottom": padding.Bottom}}
		expected := map[string]any{"inside": boxExpected(allowed)}
		if !inside {
			return ruleFailure(id, fmt.Sprintf("child outside container (child=%v allowed=%v)", childBox, allowed)), observed, expected
		}
		return nil, observed, expected
	case "below", "above", "leftOf", "rightOf":
		selectorNode, err := resolveUniqueNode(scoped, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		otherNode, err := resolveUniqueNode(scoped, rule.Other, id+".other")
		if err != nil {
			return err, nil, nil
		}
		selectorBox, err := boxForNode(selectorNode, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		otherBox, err := boxForNode(otherNode, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		observed := map[string]any{"selector": boxExpected(selectorBox), "other": boxExpected(otherBox)}
		expected := map[string]any{}
		var gap float64
		var detail string
		switch rule.Type {
		case "below":
			gap, detail = selectorBox.Top-otherBox.Bottom, "selector must be below other"
		case "above":
			gap, detail = otherBox.Top-selectorBox.Bottom, "selector must be above other"
		case "leftOf":
			gap, detail = otherBox.Left-selectorBox.Right, "selector must be leftOf other"
		case "rightOf":
			gap, detail = selectorBox.Left-otherBox.Right, "selector must be rightOf other"
		}
		observed["gap"] = gap
		tolerance := ruleTolerance(rule, request.Tolerance)
		minGap := 0.0
		if rule.MinGap != nil {
			minGap = *rule.MinGap
		}
		expected["minGap"] = minGap
		expected["tolerance"] = tolerance
		if rule.MaxGap != nil {
			expected["maxGap"] = *rule.MaxGap
		}
		if gap < minGap-tolerance || (rule.MaxGap != nil && gap > *rule.MaxGap+tolerance) {
			return ruleFailure(id, fmt.Sprintf("%s (gap=%.6g expected=[%.6g, %v] tolerance=%.6g)", detail, gap, minGap, valueOrAny(rule.MaxGap), tolerance)), observed, expected
		}
		return nil, observed, expected
	case "aligned":
		selectorNode, err := resolveUniqueNode(scoped, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		otherNode, err := resolveUniqueNode(scoped, rule.Other, id+".other")
		if err != nil {
			return err, nil, nil
		}
		selectorBox, err := boxForNode(selectorNode, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		otherBox, err := boxForNode(otherNode, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		tolerance := ruleTolerance(rule, request.Tolerance)
		value := func(out box, edge string) float64 {
			switch edge {
			case "left":
				return out.Left
			case "right":
				return out.Right
			case "top":
				return out.Top
			case "bottom":
				return out.Bottom
			case "centerX":
				return (out.Left + out.Right) / 2
			default:
				return (out.Top + out.Bottom) / 2
			}
		}
		delta := value(selectorBox, rule.Edge) - value(otherBox, rule.Edge)
		observed := map[string]any{"edge": rule.Edge, "selector": boxExpected(selectorBox), "other": boxExpected(otherBox), "delta": delta}
		expected := map[string]any{"aligned": rule.Edge, "tolerance": tolerance}
		if math.Abs(delta) > tolerance+1e-6 {
			return ruleFailure(id, fmt.Sprintf("edge=%s differs by %.6g (tolerance=%.6g)", rule.Edge, delta, tolerance)), observed, expected
		}
		return nil, observed, expected
	case "noOverlap":
		primary, err := resolveUniqueNode(scoped, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		primaryBox, err := boxForNode(primary, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		candidates, err := overlapCandidates(scoped, rule, primary, id)
		if err != nil {
			return err, nil, nil
		}
		tolerance := ruleTolerance(rule, request.Tolerance)
		overlaps := []map[string]any{}
		for _, candidate := range candidates {
			candidateBox, err := boxForNode(candidate, scoped, "logical")
			if err != nil {
				return err, nil, nil
			}
			overlapW := minFloat(primaryBox.Right, candidateBox.Right) - maxFloat(primaryBox.Left, candidateBox.Left)
			overlapH := minFloat(primaryBox.Bottom, candidateBox.Bottom) - maxFloat(primaryBox.Top, candidateBox.Top)
			if overlapW > tolerance+1e-6 && overlapH > tolerance+1e-6 {
				overlaps = append(overlaps, map[string]any{"nodeId": candidate.NodeID, "id": candidate.ID, "bounds": boxExpected(candidateBox), "overlapWidth": overlapW, "overlapHeight": overlapH})
			}
		}
		observed := map[string]any{"selector": boxExpected(primaryBox), "overlaps": overlaps, "checkedCandidates": len(candidates)}
		expected := map[string]any{"overlaps": 0, "tolerance": tolerance}
		if len(overlaps) != 0 {
			first := overlaps[0]
			return ruleFailure(id, fmt.Sprintf("overlaps %s (width=%.6g height=%.6g tolerance=%.6g)", first["nodeId"], first["overlapWidth"], first["overlapHeight"], tolerance)), observed, expected
		}
		return nil, observed, expected
	case "minTouchSize":
		node, err := resolveUniqueNode(scoped, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		out, err := boxForNode(node, scoped, "logical")
		if err != nil {
			return err, nil, nil
		}
		observed := map[string]any{"selector": boxExpected(out), "width": out.width(), "height": out.height()}
		expected := map[string]any{}
		width, height := out.width(), out.height()
		if rule.MinWidth != nil {
			expected["minWidth"] = *rule.MinWidth
			if width+1e-6 < *rule.MinWidth {
				return ruleFailure(id, fmt.Sprintf("width=%.6g below minWidth=%.6g", width, *rule.MinWidth)), observed, expected
			}
		}
		if rule.MinHeight != nil {
			expected["minHeight"] = *rule.MinHeight
			if height+1e-6 < *rule.MinHeight {
				return ruleFailure(id, fmt.Sprintf("height=%.6g below minHeight=%.6g", height, *rule.MinHeight)), observed, expected
			}
		}
		return nil, observed, expected
	case "visibleCount":
		nodes, err := resolveScopedSelector(scoped.observation, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		count := 0
		visibilities := []map[string]any{}
		for _, node := range nodes {
			if node.Visible == nil {
				return fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:visible:%s", node.NodeID), nil, nil
			}
			visibilities = append(visibilities, map[string]any{"nodeId": node.NodeID, "visible": *node.Visible})
			if *node.Visible {
				count++
			}
		}
		observed := map[string]any{"count": count, "matched": len(nodes), "nodes": visibilities}
		expected := map[string]any{}
		if rule.Exact != nil {
			expected["exact"] = *rule.Exact
			if count != *rule.Exact {
				return ruleFailure(id, fmt.Sprintf("visibleCount=%d expected=%d", count, *rule.Exact)), observed, expected
			}
		}
		if rule.Min != nil {
			expected["min"] = *rule.Min
			if count < *rule.Min {
				return ruleFailure(id, fmt.Sprintf("visibleCount=%d below min=%d", count, *rule.Min)), observed, expected
			}
		}
		if rule.Max != nil {
			expected["max"] = *rule.Max
			if count > *rule.Max {
				return ruleFailure(id, fmt.Sprintf("visibleCount=%d above max=%d", count, *rule.Max)), observed, expected
			}
		}
		return nil, observed, expected
	}
	return fmt.Errorf("LAYOUT_PARAMETERS_INVALID:rule.type:%s", rule.Type), nil, nil
}

func valueOrAny(value *float64) any {
	if value == nil {
		return "unbounded"
	}
	return *value
}

func overlapCandidates(scoped scope, rule RuleRequest, primary contracts.UINode, id string) ([]contracts.UINode, error) {
	seen := map[string]bool{}
	candidates := []contracts.UINode{}
	add := func(nodes []contracts.UINode) {
		for _, node := range nodes {
			if node.NodeID == primary.NodeID || seen[node.NodeID] {
				continue
			}
			seen[node.NodeID] = true
			candidates = append(candidates, node)
		}
	}
	for index, selector := range rule.Others {
		nodes, err := resolveUniqueNode(scoped, selector, fmt.Sprintf("%s.others[%d]", id, index))
		if err != nil {
			return nil, err
		}
		add([]contracts.UINode{nodes})
	}
	useAllVisible := len(rule.Others) == 0 || (rule.AllVisible != nil && *rule.AllVisible)
	if useAllVisible {
		var visible []contracts.UINode
		var walk func([]contracts.UINode) error
		walk = func(nodes []contracts.UINode) error {
			for _, node := range nodes {
				if node.Visible == nil {
					return fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:visible:%s", node.NodeID)
				}
				if *node.Visible && node.NodeID != primary.NodeID {
					visible = append(visible, node)
				}
				if err := walk(node.Children); err != nil {
					return err
				}
			}
			return nil
		}
		if err := walk(scoped.tree); err != nil {
			return nil, err
		}
		add(visible)
	}
	return candidates, nil
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
