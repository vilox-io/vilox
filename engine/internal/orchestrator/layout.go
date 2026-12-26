package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Layout assertions are deterministic. Native UINode.Bounds are physical
// pixels clipped to the capture viewport. viewport.transform carries
// [physical/logical on X, 0, 0, physical/logical on Y, 0, 0]. Rules evaluate
// in logical coordinates by dividing bounds by that transform; when an old
// archive lacks a valid transform we fall back to physicalSize/logicalSize,
// then to 1 (which treats equal physical and logical sizes as 1:1).

type layoutPadding struct {
	Left   float64
	Right  float64
	Top    float64
	Bottom float64
}

type layoutRuleRequest struct {
	Type       string
	ID         string
	Selector   any
	Container  any
	Other      any
	Others     []any
	Padding    *layoutPadding
	Edge       string
	MinGap     *float64
	MaxGap     *float64
	Tolerance  *float64
	AllVisible *bool
	MinWidth   *float64
	MinHeight  *float64
	Min        *int
	Max        *int
	Exact      *int
}

type layoutRequest struct {
	ObligationID         string
	Root                 any
	Rules                []layoutRuleRequest
	Snapshot             json.RawMessage
	ExpectedSnapshotPath string
	IgnoreSelectors      []any
	IgnoreTextSelectors  []any
	CoordinateSpace      string
	Tolerance            float64
	CompareText          *bool
	StrictOrder          bool
	SiblingOrder         bool
	MaxExtraNodes        int
	MaxMissingNodes      int
}

type layoutBox struct {
	Left   float64
	Top    float64
	Right  float64
	Bottom float64
}

func (b layoutBox) width() float64  { return b.Right - b.Left }
func (b layoutBox) height() float64 { return b.Bottom - b.Top }

type layoutTransform struct {
	ScaleX      float64
	ScaleY      float64
	Source      string
	PhysicalW   float64
	PhysicalH   float64
	LogicalW    float64
	LogicalH    float64
	TransformOK bool
}

func layoutTransformFromViewport(viewport map[string]any) layoutTransform {
	out := layoutTransform{ScaleX: 1, ScaleY: 1, Source: "default-1"}
	if viewport == nil {
		return out
	}
	physicalW, physicalH := viewportPair(viewport, "physicalSize")
	logicalW, logicalH := viewportPair(viewport, "logicalSize")
	out.PhysicalW, out.PhysicalH = float64(physicalW), float64(physicalH)
	out.LogicalW, out.LogicalH = float64(logicalW), float64(logicalH)
	if scaleX, scaleY, ok := viewportTransform(viewport); ok {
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

func layoutPhysicalBounds(raw []int64) (layoutBox, bool) {
	if len(raw) != 4 {
		return layoutBox{}, false
	}
	box := layoutBox{Left: float64(raw[0]), Top: float64(raw[1]), Right: float64(raw[2]), Bottom: float64(raw[3])}
	if !layoutFinite(box.Left) || !layoutFinite(box.Top) || !layoutFinite(box.Right) || !layoutFinite(box.Bottom) ||
		box.Right < box.Left || box.Bottom < box.Top {
		return layoutBox{}, false
	}
	return box, true
}

func layoutBoxToCoordinates(box layoutBox, tr layoutTransform, coordinateSpace string) layoutBox {
	if coordinateSpace == "physical" {
		return box
	}
	logical := layoutBox{Left: box.Left / tr.ScaleX, Top: box.Top / tr.ScaleY, Right: box.Right / tr.ScaleX, Bottom: box.Bottom / tr.ScaleY}
	if coordinateSpace != "ratio" {
		return logical
	}
	if tr.LogicalW <= 0 || tr.LogicalH <= 0 {
		return logical
	}
	return layoutBox{
		Left: logical.Left / tr.LogicalW, Top: logical.Top / tr.LogicalH,
		Right: logical.Right / tr.LogicalW, Bottom: logical.Bottom / tr.LogicalH,
	}
}

func layoutFinite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func layoutPaddingFromRaw(raw any) (*layoutPadding, error) {
	if raw == nil {
		return &layoutPadding{}, nil
	}
	switch value := raw.(type) {
	case float64, json.Number, int:
		parsed, ok := numericFloat(value)
		if !ok || parsed < 0 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		return &layoutPadding{Left: parsed, Right: parsed, Top: parsed, Bottom: parsed}, nil
	case []any:
		if len(value) != 4 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		parts := make([]float64, 4)
		for index, item := range value {
			parsed, ok := numericFloat(item)
			if !ok || parsed < 0 {
				return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
			}
			parts[index] = parsed
		}
		return &layoutPadding{Left: parts[0], Right: parts[1], Top: parts[2], Bottom: parts[3]}, nil
	case []float64:
		if len(value) != 4 {
			return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
		}
		for _, item := range value {
			if item < 0 || !layoutFinite(item) {
				return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
			}
		}
		return &layoutPadding{Left: value[0], Right: value[1], Top: value[2], Bottom: value[3]}, nil
	}
	return nil, errors.New("LAYOUT_PARAMETERS_INVALID:padding")
}

func decodeLayoutRequest(params map[string]any) (layoutRequest, error) {
	out := layoutRequest{}
	if id, ok := params["obligationId"].(string); ok {
		out.ObligationID = id
	}
	if out.ObligationID == "" {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:obligationId")
	}
	out.Root = params["root"]
	if raw, exists := params["snapshot"]; exists && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:snapshot")
		}
		out.Snapshot = encoded
	}
	if value, ok := params["expectedSnapshotPath"].(string); ok {
		out.ExpectedSnapshotPath = value
	}
	space, _ := params["coordinateSpace"].(string)
	if space == "" {
		space = "logical"
	}
	if space != "logical" && space != "physical" && space != "ratio" {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:coordinateSpace")
	}
	out.CoordinateSpace = space
	if raw, exists := params["tolerance"]; exists && raw != nil {
		tolerance, ok := numericFloat(raw)
		if !ok || tolerance < 0 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:tolerance")
		}
		out.Tolerance = tolerance
	}
	if raw, ok := params["compareText"].(bool); ok {
		value := raw
		out.CompareText = &value
	}
	if rawOrder, ok := params["order"].(map[string]any); ok {
		if raw, ok := rawOrder["strictOrder"].(bool); ok {
			out.StrictOrder = raw
		}
		if raw, ok := rawOrder["siblingOrder"].(bool); ok {
			out.SiblingOrder = raw
		}
	}
	if raw, exists := params["maxExtraNodes"]; exists && raw != nil {
		value, ok := contracts.JSONInteger(raw)
		if !ok || value < 0 || value > 10000 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:maxExtraNodes")
		}
		out.MaxExtraNodes = int(value)
	}
	if raw, exists := params["maxMissingNodes"]; exists && raw != nil {
		value, ok := contracts.JSONInteger(raw)
		if !ok || value < 0 || value > 10000 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:maxMissingNodes")
		}
		out.MaxMissingNodes = int(value)
	}
	for _, key := range []string{"ignoreSelectors", "ignoreTextSelectors"} {
		raw, exists := params[key]
		if !exists || raw == nil {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:" + key)
		}
		for _, item := range list {
			if item == nil {
				return out, errors.New("LAYOUT_PARAMETERS_INVALID:" + key)
			}
		}
		if key == "ignoreSelectors" {
			out.IgnoreSelectors = list
		} else {
			out.IgnoreTextSelectors = list
		}
	}
	if raw, exists := params["rules"]; exists && raw != nil {
		list, ok := raw.([]any)
		if !ok || len(list) == 0 {
			return out, errors.New("LAYOUT_PARAMETERS_INVALID:rules")
		}
		out.Rules = make([]layoutRuleRequest, 0, len(list))
		for index, item := range list {
			object, ok := item.(map[string]any)
			if !ok {
				return out, fmt.Errorf("LAYOUT_PARAMETERS_INVALID:rules[%d]", index)
			}
			rule, err := decodeLayoutRule(object)
			if err != nil {
				return out, err
			}
			out.Rules = append(out.Rules, rule)
		}
	}
	hasRules := len(out.Rules) != 0
	hasSnapshot := len(out.Snapshot) != 0 || out.ExpectedSnapshotPath != ""
	if hasRules == hasSnapshot {
		return out, errors.New("LAYOUT_PARAMETERS_INVALID:exactly one of rules or snapshot/expectedSnapshotPath is required")
	}
	return out, nil
}

func decodeLayoutRule(object map[string]any) (layoutRuleRequest, error) {
	rule := layoutRuleRequest{}
	rule.Type, _ = object["type"].(string)
	rule.ID, _ = object["id"].(string)
	rule.Selector = object["selector"]
	rule.Container = object["container"]
	rule.Other = object["other"]
	rule.Edge, _ = object["edge"].(string)
	switch rule.Type {
	case "inside", "below", "above", "leftOf", "rightOf", "aligned", "noOverlap", "minTouchSize", "visibleCount":
	default:
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.type")
	}
	if rule.Selector == nil {
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.selector")
	}
	if raw, ok := object["others"]; ok && raw != nil {
		list, valid := raw.([]any)
		if !valid {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.others")
		}
		for _, item := range list {
			if item == nil {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.others")
			}
		}
		rule.Others = list
	}
	for _, field := range []struct {
		key    string
		target **float64
	}{
		{"minGap", &rule.MinGap}, {"maxGap", &rule.MaxGap}, {"tolerance", &rule.Tolerance},
		{"minWidth", &rule.MinWidth}, {"minHeight", &rule.MinHeight},
	} {
		if raw, exists := object[field.key]; exists && raw != nil {
			value, ok := numericFloat(raw)
			if !ok || value < 0 {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule." + field.key)
			}
			*field.target = &value
		}
	}
	if rule.MinGap != nil && rule.MaxGap != nil && *rule.MinGap > *rule.MaxGap {
		return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.minGap>maxGap")
	}
	for _, field := range []struct {
		key    string
		target **int
	}{
		{"min", &rule.Min}, {"max", &rule.Max}, {"exact", &rule.Exact},
	} {
		if raw, exists := object[field.key]; exists && raw != nil {
			value, ok := contracts.JSONInteger(raw)
			if !ok || value < 0 || value > 100000 {
				return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule." + field.key)
			}
			parsed := int(value)
			*field.target = &parsed
		}
	}
	if raw, exists := object["allVisible"]; exists && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.allVisible")
		}
		rule.AllVisible = &value
	}
	if raw, exists := object["padding"]; exists && raw != nil {
		padding, err := layoutPaddingFromRaw(raw)
		if err != nil {
			return rule, err
		}
		rule.Padding = padding
	}
	switch rule.Type {
	case "inside":
		if rule.Container == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.container")
		}
	case "below", "above", "leftOf", "rightOf":
		if rule.Other == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.other")
		}
	case "aligned":
		if rule.Other == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.other")
		}
		switch rule.Edge {
		case "left", "right", "top", "bottom", "centerX", "centerY":
		default:
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.edge")
		}
	case "minTouchSize":
		if rule.MinWidth == nil && rule.MinHeight == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.minTouchSize")
		}
	case "visibleCount":
		if rule.Min == nil && rule.Max == nil && rule.Exact == nil {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
		if rule.Exact != nil && (rule.Min != nil || rule.Max != nil) {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
		if rule.Min != nil && rule.Max != nil && *rule.Min > *rule.Max {
			return rule, errors.New("LAYOUT_PARAMETERS_INVALID:rule.visibleCount")
		}
	}
	return rule, nil
}

type layoutRuleFact struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Status   string         `json:"status"`
	Code     string         `json:"code,omitempty"`
	Message  string         `json:"message,omitempty"`
	Observed map[string]any `json:"observed,omitempty"`
	Expected map[string]any `json:"expected,omitempty"`
}

type layoutDifference struct {
	Path     string `json:"path"`
	Field    string `json:"field,omitempty"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	Reason   string `json:"reason"`
}

type layoutFacts struct {
	Mode               string              `json:"mode"`
	CoordinateSystem   string              `json:"coordinateSystem"`
	Transform          map[string]any      `json:"transform"`
	PhysicalSize       []float64           `json:"physicalSize,omitempty"`
	LogicalSize        []float64           `json:"logicalSize,omitempty"`
	RenderProfile      string              `json:"renderProfile,omitempty"`
	Tolerance          float64             `json:"tolerance"`
	Rules              []layoutRuleFact    `json:"rules,omitempty"`
	FailedRules        []layoutRuleFact    `json:"failedRules,omitempty"`
	Differences        []layoutDifference  `json:"differences,omitempty"`
	ExtraNodes         int                 `json:"extraNodes,omitempty"`
	MissingNodes       int                 `json:"missingNodes,omitempty"`
	ActualSnapshot     *layoutSnapshotNode `json:"actualSnapshot,omitempty"`
	ExpectedSnapshot   *layoutSnapshotNode `json:"expectedSnapshot,omitempty"`
	ObservationFacts   map[string]any      `json:"observationFacts,omitempty"`
	UnavailableReasons []string            `json:"unavailableReasons,omitempty"`
}

type layoutEvaluation struct {
	Facts layoutFacts
	Err   error
}

type layoutScope struct {
	observation contracts.Observation
	tree        []contracts.UINode
	transform   layoutTransform
}

func layoutScopeFor(observation contracts.Observation, root any) (layoutScope, error) {
	scope := layoutScope{
		observation: observation,
		tree:        observation.Tree,
		transform:   layoutTransformFromViewport(observation.Viewport),
	}
	if root == nil {
		return scope, nil
	}
	nodes, err := resolveScopedSelector(observation, root, "root")
	if err != nil {
		return scope, err
	}
	if len(nodes) == 0 {
		return scope, errors.New("LAYOUT_TARGET_NOT_FOUND:root")
	}
	if len(nodes) > 1 {
		return scope, errors.New("LAYOUT_TARGET_AMBIGUOUS:root")
	}
	subtree, ok := layoutFindSubtree(observation.Tree, nodes[0].NodeID)
	if !ok {
		return scope, errors.New("LAYOUT_FACT_UNAVAILABLE:root.subtree")
	}
	scope.tree = []contracts.UINode{subtree}
	scope.observation.Tree = scope.tree
	return scope, nil
}

func resolveScopedSelector(observation contracts.Observation, selector any, label string) ([]contracts.UINode, error) {
	nodes, err := resolveCapturedSelector(observation, selector)
	if err != nil {
		if errors.Is(err, uiselectFactsUnavailable()) || strings.Contains(err.Error(), "SELECTOR_FACTS_UNAVAILABLE") {
			return nil, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:%s:%v", label, err)
		}
		return nil, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:%s:%v", label, err)
	}
	return nodes, nil
}

// Kept as a tiny indirection so this file does not need another import solely
// for an error sentinel comparison; the string check above remains authoritative.
func uiselectFactsUnavailable() error { return errors.New("SELECTOR_FACTS_UNAVAILABLE") }

func resolveUniqueLayoutNode(scope layoutScope, selector any, label string) (contracts.UINode, error) {
	nodes, err := resolveScopedSelector(scope.observation, selector, label)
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

func layoutFindSubtree(nodes []contracts.UINode, nodeID string) (contracts.UINode, bool) {
	for _, node := range nodes {
		if node.NodeID == nodeID {
			return node, true
		}
		if child, ok := layoutFindSubtree(node.Children, nodeID); ok {
			return child, true
		}
	}
	return contracts.UINode{}, false
}

func layoutBoxForNode(node contracts.UINode, scope layoutScope, coordinateSpace string) (layoutBox, error) {
	box, ok := layoutPhysicalBounds(node.Bounds)
	if !ok {
		return layoutBox{}, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:bounds:%s", node.NodeID)
	}
	return layoutBoxToCoordinates(box, scope.transform, coordinateSpace), nil
}

func layoutRuleIdentifier(rule layoutRuleRequest, index int) string {
	if strings.TrimSpace(rule.ID) != "" {
		return strings.ReplaceAll(strings.TrimSpace(rule.ID), ":", "_")
	}
	return fmt.Sprintf("%s-%d", rule.Type, index+1)
}

func layoutRuleFailure(ruleID, detail string) error {
	return fmt.Errorf("LAYOUT_RULE_FAILED:%s:%s", ruleID, detail)
}

func layoutBoxExpected(box layoutBox) map[string]any {
	return map[string]any{"left": box.Left, "top": box.Top, "right": box.Right, "bottom": box.Bottom, "width": box.width(), "height": box.height()}
}

func layoutRuleTolerance(rule layoutRuleRequest, fallback float64) float64 {
	if rule.Tolerance != nil {
		return *rule.Tolerance
	}
	return fallback
}

func evaluateLayoutRules(observation contracts.Observation, request layoutRequest) layoutEvaluation {
	scope, err := layoutScopeFor(observation, request.Root)
	facts := layoutFacts{
		Mode:             "rules",
		CoordinateSystem: "logical",
		Transform:        layoutTransformFacts(scope.transform),
		PhysicalSize:     []float64{scope.transform.PhysicalW, scope.transform.PhysicalH},
		LogicalSize:      []float64{scope.transform.LogicalW, scope.transform.LogicalH},
		Tolerance:        request.Tolerance,
	}
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return layoutEvaluation{Facts: facts, Err: err}
	}
	var firstErr error
	for index, rule := range request.Rules {
		id := layoutRuleIdentifier(rule, index)
		fact := layoutRuleFact{ID: id, Type: rule.Type, Status: "pass"}
		ruleErr, observed, expected := evaluateSingleLayoutRule(scope, request, rule, id)
		fact.Observed, fact.Expected = observed, expected
		if ruleErr != nil {
			fact.Status = "fail"
			fact.Code = layoutCodeOf(ruleErr)
			fact.Message = ruleErr.Error()
			if firstErr == nil {
				firstErr = ruleErr
			}
			facts.FailedRules = append(facts.FailedRules, fact)
		}
		facts.Rules = append(facts.Rules, fact)
	}
	return layoutEvaluation{Facts: facts, Err: firstErr}
}

func layoutCodeOf(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if end := strings.IndexByte(text, ':'); end > 0 {
		return text[:end]
	}
	return text
}

func layoutTransformFacts(tr layoutTransform) map[string]any {
	return map[string]any{
		"scaleX": tr.ScaleX, "scaleY": tr.ScaleY, "source": tr.Source,
		"physicalSize": []float64{tr.PhysicalW, tr.PhysicalH}, "logicalSize": []float64{tr.LogicalW, tr.LogicalH},
		"boundsUnit": "physical-pixels", "ruleCoordinateSystem": "logical",
	}
}

func evaluateSingleLayoutRule(scope layoutScope, request layoutRequest, rule layoutRuleRequest, id string) (error, map[string]any, map[string]any) {
	switch rule.Type {
	case "inside":
		child, err := resolveUniqueLayoutNode(scope, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		container, err := resolveUniqueLayoutNode(scope, rule.Container, id+".container")
		if err != nil {
			return err, nil, nil
		}
		childBox, err := layoutBoxForNode(child, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		containerBox, err := layoutBoxForNode(container, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		padding := rule.Padding
		if padding == nil {
			padding = &layoutPadding{}
		}
		allowed := layoutBox{Left: containerBox.Left + padding.Left, Top: containerBox.Top + padding.Top, Right: containerBox.Right - padding.Right, Bottom: containerBox.Bottom - padding.Bottom}
		const eps = 1e-6
		inside := childBox.Left+eps >= allowed.Left && childBox.Top+eps >= allowed.Top && childBox.Right-eps <= allowed.Right && childBox.Bottom-eps <= allowed.Bottom
		observed := map[string]any{"selector": layoutBoxExpected(childBox), "container": layoutBoxExpected(containerBox), "padding": map[string]any{"left": padding.Left, "right": padding.Right, "top": padding.Top, "bottom": padding.Bottom}}
		expected := map[string]any{"inside": layoutBoxExpected(allowed)}
		if !inside {
			return layoutRuleFailure(id, fmt.Sprintf("child outside container (child=%v allowed=%v)", childBox, allowed)), observed, expected
		}
		return nil, observed, expected
	case "below", "above", "leftOf", "rightOf":
		selectorNode, err := resolveUniqueLayoutNode(scope, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		otherNode, err := resolveUniqueLayoutNode(scope, rule.Other, id+".other")
		if err != nil {
			return err, nil, nil
		}
		selectorBox, err := layoutBoxForNode(selectorNode, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		otherBox, err := layoutBoxForNode(otherNode, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		observed := map[string]any{"selector": layoutBoxExpected(selectorBox), "other": layoutBoxExpected(otherBox)}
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
		tolerance := layoutRuleTolerance(rule, request.Tolerance)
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
			return layoutRuleFailure(id, fmt.Sprintf("%s (gap=%.6g expected=[%.6g, %v] tolerance=%.6g)", detail, gap, minGap, valueOrAny(rule.MaxGap), tolerance)), observed, expected
		}
		return nil, observed, expected
	case "aligned":
		selectorNode, err := resolveUniqueLayoutNode(scope, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		otherNode, err := resolveUniqueLayoutNode(scope, rule.Other, id+".other")
		if err != nil {
			return err, nil, nil
		}
		selectorBox, err := layoutBoxForNode(selectorNode, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		otherBox, err := layoutBoxForNode(otherNode, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		tolerance := layoutRuleTolerance(rule, request.Tolerance)
		value := func(box layoutBox, edge string) float64 {
			switch edge {
			case "left":
				return box.Left
			case "right":
				return box.Right
			case "top":
				return box.Top
			case "bottom":
				return box.Bottom
			case "centerX":
				return (box.Left + box.Right) / 2
			default:
				return (box.Top + box.Bottom) / 2
			}
		}
		delta := value(selectorBox, rule.Edge) - value(otherBox, rule.Edge)
		observed := map[string]any{"edge": rule.Edge, "selector": layoutBoxExpected(selectorBox), "other": layoutBoxExpected(otherBox), "delta": delta}
		expected := map[string]any{"aligned": rule.Edge, "tolerance": tolerance}
		if math.Abs(delta) > tolerance+1e-6 {
			return layoutRuleFailure(id, fmt.Sprintf("edge=%s differs by %.6g (tolerance=%.6g)", rule.Edge, delta, tolerance)), observed, expected
		}
		return nil, observed, expected
	case "noOverlap":
		primary, err := resolveUniqueLayoutNode(scope, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		primaryBox, err := layoutBoxForNode(primary, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		candidates, err := layoutOverlapCandidates(scope, rule, primary, id)
		if err != nil {
			return err, nil, nil
		}
		tolerance := layoutRuleTolerance(rule, request.Tolerance)
		overlaps := []map[string]any{}
		for _, candidate := range candidates {
			candidateBox, err := layoutBoxForNode(candidate, scope, "logical")
			if err != nil {
				return err, nil, nil
			}
			overlapW := minFloat(primaryBox.Right, candidateBox.Right) - maxFloat(primaryBox.Left, candidateBox.Left)
			overlapH := minFloat(primaryBox.Bottom, candidateBox.Bottom) - maxFloat(primaryBox.Top, candidateBox.Top)
			if overlapW > tolerance+1e-6 && overlapH > tolerance+1e-6 {
				overlaps = append(overlaps, map[string]any{"nodeId": candidate.NodeID, "id": candidate.ID, "bounds": layoutBoxExpected(candidateBox), "overlapWidth": overlapW, "overlapHeight": overlapH})
			}
		}
		observed := map[string]any{"selector": layoutBoxExpected(primaryBox), "overlaps": overlaps, "checkedCandidates": len(candidates)}
		expected := map[string]any{"overlaps": 0, "tolerance": tolerance}
		if len(overlaps) != 0 {
			first := overlaps[0]
			return layoutRuleFailure(id, fmt.Sprintf("overlaps %s (width=%.6g height=%.6g tolerance=%.6g)", first["nodeId"], first["overlapWidth"], first["overlapHeight"], tolerance)), observed, expected
		}
		return nil, observed, expected
	case "minTouchSize":
		node, err := resolveUniqueLayoutNode(scope, rule.Selector, id+".selector")
		if err != nil {
			return err, nil, nil
		}
		box, err := layoutBoxForNode(node, scope, "logical")
		if err != nil {
			return err, nil, nil
		}
		observed := map[string]any{"selector": layoutBoxExpected(box), "width": box.width(), "height": box.height()}
		expected := map[string]any{}
		width, height := box.width(), box.height()
		if rule.MinWidth != nil {
			expected["minWidth"] = *rule.MinWidth
			if width+1e-6 < *rule.MinWidth {
				return layoutRuleFailure(id, fmt.Sprintf("width=%.6g below minWidth=%.6g", width, *rule.MinWidth)), observed, expected
			}
		}
		if rule.MinHeight != nil {
			expected["minHeight"] = *rule.MinHeight
			if height+1e-6 < *rule.MinHeight {
				return layoutRuleFailure(id, fmt.Sprintf("height=%.6g below minHeight=%.6g", height, *rule.MinHeight)), observed, expected
			}
		}
		return nil, observed, expected
	case "visibleCount":
		nodes, err := resolveScopedSelector(scope.observation, rule.Selector, id+".selector")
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
				return layoutRuleFailure(id, fmt.Sprintf("visibleCount=%d expected=%d", count, *rule.Exact)), observed, expected
			}
		}
		if rule.Min != nil {
			expected["min"] = *rule.Min
			if count < *rule.Min {
				return layoutRuleFailure(id, fmt.Sprintf("visibleCount=%d below min=%d", count, *rule.Min)), observed, expected
			}
		}
		if rule.Max != nil {
			expected["max"] = *rule.Max
			if count > *rule.Max {
				return layoutRuleFailure(id, fmt.Sprintf("visibleCount=%d above max=%d", count, *rule.Max)), observed, expected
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

func layoutOverlapCandidates(scope layoutScope, rule layoutRuleRequest, primary contracts.UINode, id string) ([]contracts.UINode, error) {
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
		nodes, err := resolveUniqueLayoutNode(scope, selector, fmt.Sprintf("%s.others[%d]", id, index))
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
		if err := walk(scope.tree); err != nil {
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

// Snapshot comparison uses stable semantic fields and logical geometry. Later
// optional fields are compared only when present in the expected snapshot.
type layoutSnapshotNode struct {
	ID         string               `json:"id,omitempty"`
	Role       string               `json:"role,omitempty"`
	Type       string               `json:"type,omitempty"`
	Text       string               `json:"text,omitempty"`
	Visible    *bool                `json:"visible,omitempty"`
	Bounds     []float64            `json:"bounds"`
	Children   []layoutSnapshotNode `json:"children,omitempty"`
	ignoreText bool
	textKnown  bool
}

type layoutSnapshotInput struct {
	ID       *string               `json:"id"`
	Role     *string               `json:"role"`
	Type     *string               `json:"type"`
	Text     *string               `json:"text"`
	Visible  *bool                 `json:"visible"`
	Bounds   *[]float64            `json:"bounds"`
	Children []layoutSnapshotInput `json:"children"`
}

func layoutSnapshotFromInput(input layoutSnapshotInput) (layoutSnapshotNode, error) {
	node := layoutSnapshotNode{Visible: input.Visible}
	if input.Bounds != nil {
		if len(*input.Bounds) != 4 {
			return layoutSnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
		}
		node.Bounds = append([]float64(nil), (*input.Bounds)...)
		for _, value := range node.Bounds {
			if !layoutFinite(value) {
				return layoutSnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
			}
		}
		if node.Bounds[2] < node.Bounds[0] || node.Bounds[3] < node.Bounds[1] {
			return layoutSnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
		}
	}
	if input.ID != nil {
		node.ID = *input.ID
	}
	if input.Role != nil {
		node.Role = *input.Role
	}
	if input.Type != nil {
		node.Type = *input.Type
	}
	if input.Text != nil {
		node.Text = *input.Text
	}
	node.textKnown = input.Text != nil
	node.Children = make([]layoutSnapshotNode, 0, len(input.Children))
	for _, child := range input.Children {
		parsed, err := layoutSnapshotFromInput(child)
		if err != nil {
			return layoutSnapshotNode{}, err
		}
		node.Children = append(node.Children, parsed)
	}
	return node, nil
}

func parseLayoutSnapshotJSON(raw []byte) (layoutSnapshotNode, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return layoutSnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:json")
	}
	if nested, ok := object["root"]; ok {
		raw = nested
	} else if nested, ok := object["snapshot"]; ok {
		raw = nested
	}
	var input layoutSnapshotInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return layoutSnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:json")
	}
	return layoutSnapshotFromInput(input)
}

func layoutNodeType(node contracts.UINode) string {
	if node.TypeName != "" {
		return node.TypeName
	}
	return node.Class
}

func layoutNodeFieldUnavailable(node contracts.UINode, field string) bool {
	for _, candidate := range node.UnavailableFields {
		if candidate == field {
			return true
		}
	}
	return false
}

func normalizeLayoutSnapshot(scope layoutScope, request layoutRequest) (layoutSnapshotNode, map[string]bool, error) {
	ignoreNodes := map[string]bool{}
	for index, selector := range request.IgnoreSelectors {
		nodes, err := resolveScopedSelector(scope.observation, selector, fmt.Sprintf("ignoreSelectors[%d]", index))
		if err != nil {
			return layoutSnapshotNode{}, nil, err
		}
		for _, node := range nodes {
			ignoreNodes[node.NodeID] = true
		}
	}
	ignoreTextNodes := map[string]bool{}
	for index, selector := range request.IgnoreTextSelectors {
		nodes, err := resolveScopedSelector(scope.observation, selector, fmt.Sprintf("ignoreTextSelectors[%d]", index))
		if err != nil {
			return layoutSnapshotNode{}, nil, err
		}
		for _, node := range nodes {
			ignoreTextNodes[node.NodeID] = true
		}
	}
	var convert func(nodes []contracts.UINode, inheritedIgnore bool, inheritedIgnoreText bool) ([]layoutSnapshotNode, map[string]bool, error)
	convert = func(nodes []contracts.UINode, inheritedIgnore bool, inheritedIgnoreText bool) ([]layoutSnapshotNode, map[string]bool, error) {
		out := []layoutSnapshotNode{}
		ignoredKeys := map[string]bool{}
		for _, node := range nodes {
			if inheritedIgnore || ignoreNodes[node.NodeID] {
				if node.ID != "" {
					ignoredKeys["id:"+node.ID] = true
				}
				continue
			}
			box, ok := layoutPhysicalBounds(node.Bounds)
			if !ok {
				return nil, nil, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:bounds:%s", node.NodeID)
			}
			coordinateBox := layoutBoxToCoordinates(box, scope.transform, request.CoordinateSpace)
			item := layoutSnapshotNode{
				ID:         node.ID,
				Role:       "",
				Type:       layoutNodeType(node),
				Bounds:     []float64{coordinateBox.Left, coordinateBox.Top, coordinateBox.Right, coordinateBox.Bottom},
				Visible:    node.Visible,
				ignoreText: inheritedIgnoreText || ignoreTextNodes[node.NodeID],
				textKnown:  !layoutNodeFieldUnavailable(node, "text"),
			}
			if node.Role != nil {
				item.Role = *node.Role
			}
			if item.textKnown {
				item.Text = node.Text
			}
			children, childIgnored, err := convert(node.Children, false, item.ignoreText)
			if err != nil {
				return nil, nil, err
			}
			item.Children = children
			for key := range childIgnored {
				ignoredKeys[key] = true
			}
			out = append(out, item)
		}
		return out, ignoredKeys, nil
	}
	roots, ignoredKeys, err := convert(scope.tree, false, false)
	if err != nil {
		return layoutSnapshotNode{}, nil, err
	}
	if len(roots) == 1 {
		return roots[0], ignoredKeys, nil
	}
	physical := [4]float64{0, 0, scope.transform.PhysicalW, scope.transform.PhysicalH}
	if physical[2] == 0 && physical[3] == 0 && scope.transform.LogicalW > 0 && scope.transform.LogicalH > 0 {
		physical = [4]float64{0, 0, scope.transform.LogicalW * scope.transform.ScaleX, scope.transform.LogicalH * scope.transform.ScaleY}
	}
	logical := layoutBoxToCoordinates(layoutBox{Left: physical[0], Top: physical[1], Right: physical[2], Bottom: physical[3]}, scope.transform, request.CoordinateSpace)
	return layoutSnapshotNode{Bounds: []float64{logical.Left, logical.Top, logical.Right, logical.Bottom}, Children: roots, textKnown: true}, ignoredKeys, nil
}

func filterExpectedIgnored(node layoutSnapshotNode, ignored map[string]bool) layoutSnapshotNode {
	filteredChildren := []layoutSnapshotNode{}
	removed := map[string]bool{}
	for _, child := range node.Children {
		if child.ID != "" && ignored["id:"+child.ID] {
			removed["id:"+child.ID] = true
			continue
		}
		filtered := filterExpectedIgnored(child, ignored)
		filteredChildren = append(filteredChildren, filtered)
	}
	node.Children = filteredChildren
	return node
}

func evaluateLayoutSnapshot(observation contracts.Observation, request layoutRequest, expectedRaw []byte) layoutEvaluation {
	scope, err := layoutScopeFor(observation, request.Root)
	facts := layoutFacts{
		Mode:             "snapshot",
		CoordinateSystem: request.CoordinateSpace,
		Transform:        layoutTransformFacts(scope.transform),
		PhysicalSize:     []float64{scope.transform.PhysicalW, scope.transform.PhysicalH},
		LogicalSize:      []float64{scope.transform.LogicalW, scope.transform.LogicalH},
		Tolerance:        request.Tolerance,
	}
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return layoutEvaluation{Facts: facts, Err: err}
	}
	expected, err := parseLayoutSnapshotJSON(expectedRaw)
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return layoutEvaluation{Facts: facts, Err: err}
	}
	actual, ignoredKeys, err := normalizeLayoutSnapshot(scope, request)
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return layoutEvaluation{Facts: facts, Err: err}
	}
	if len(ignoredKeys) != 0 {
		expected = filterExpectedIgnored(expected, ignoredKeys)
	}
	compareText := true
	if request.CompareText != nil {
		compareText = *request.CompareText
	}
	comparison := layoutSnapshotComparison{
		compareText:      compareText,
		tolerance:        request.Tolerance,
		strictOrder:      request.StrictOrder,
		siblingOrder:     request.SiblingOrder,
		maxExtraNodes:    request.MaxExtraNodes,
		maxMissingNodes:  request.MaxMissingNodes,
		ignoredTextPaths: map[string]bool{},
	}
	comparison.compareNode(expected, actual, "$", true)
	facts.Differences = comparison.differences
	facts.ExtraNodes = comparison.extraNodes
	facts.MissingNodes = comparison.missingNodes
	facts.ActualSnapshot = cloneSnapshotPointer(actual)
	facts.ExpectedSnapshot = cloneSnapshotPointer(expected)
	overBudget := comparison.extraNodes > request.MaxExtraNodes || comparison.missingNodes > request.MaxMissingNodes
	if len(comparison.differences) != 0 || overBudget {
		summary := fmt.Sprintf("differences=%d extra=%d missing=%d", len(comparison.differences), comparison.extraNodes, comparison.missingNodes)
		facts.UnavailableReasons = []string{"LAYOUT_SNAPSHOT_MISMATCH:" + summary}
		return layoutEvaluation{Facts: facts, Err: fmt.Errorf("LAYOUT_SNAPSHOT_MISMATCH:%s", summary)}
	}
	return layoutEvaluation{Facts: facts}
}

func cloneSnapshotPointer(node layoutSnapshotNode) *layoutSnapshotNode {
	copy := cloneSnapshot(node)
	return &copy
}

func cloneSnapshot(node layoutSnapshotNode) layoutSnapshotNode {
	out := node
	out.Bounds = append([]float64(nil), node.Bounds...)
	out.Children = make([]layoutSnapshotNode, len(node.Children))
	for index, child := range node.Children {
		out.Children[index] = cloneSnapshot(child)
	}
	return out
}

type layoutSnapshotComparison struct {
	compareText      bool
	tolerance        float64
	strictOrder      bool
	siblingOrder     bool
	maxExtraNodes    int
	maxMissingNodes  int
	extraNodes       int
	missingNodes     int
	orderViolations  int
	differences      []layoutDifference
	ignoredTextPaths map[string]bool
}

func (c *layoutSnapshotComparison) addDiff(path, field, reason string, expected, actual any) {
	c.differences = append(c.differences, layoutDifference{Path: path, Field: field, Reason: reason, Expected: expected, Actual: actual})
}

func (c *layoutSnapshotComparison) compareNode(expected, actual layoutSnapshotNode, path string, root bool) {
	if c.compareText && expected.textKnown && !actual.ignoreText {
		if !actual.textKnown {
			c.addDiff(path, "text", "actual text fact unavailable", expected.Text, nil)
		} else if expected.Text != actual.Text {
			c.addDiff(path, "text", "text differs", expected.Text, actual.Text)
		}
	}
	if expected.ID != "" && expected.ID != actual.ID {
		c.addDiff(path, "id", "id differs", expected.ID, actual.ID)
	}
	if expected.Role != "" && expected.Role != actual.Role {
		c.addDiff(path, "role", "role differs", expected.Role, actual.Role)
	}
	if expected.Type != "" && expected.Type != actual.Type {
		c.addDiff(path, "type", "type differs", expected.Type, actual.Type)
	}
	if expected.Visible != nil {
		if actual.Visible == nil {
			c.addDiff(path, "visible", "actual visibility fact unavailable", *expected.Visible, nil)
		} else if *expected.Visible != *actual.Visible {
			c.addDiff(path, "visible", "visibility differs", *expected.Visible, *actual.Visible)
		}
	}
	if len(expected.Bounds) == 4 && len(actual.Bounds) == 4 {
		for index, field := range []string{"left", "top", "right", "bottom"} {
			if math.Abs(expected.Bounds[index]-actual.Bounds[index]) > c.tolerance+1e-6 {
				c.addDiff(fmt.Sprintf("%s.bounds.%s", path, field), field, "bounds differ beyond tolerance", expected.Bounds[index], actual.Bounds[index])
			}
		}
	} else if len(expected.Bounds) == 4 {
		c.addDiff(path, "bounds", "actual bounds unavailable", expected.Bounds, nil)
	}
	c.compareChildren(expected.Children, actual.Children, path, root)
}

func (c *layoutSnapshotComparison) compareChildren(expected, actual []layoutSnapshotNode, path string, root bool) {
	if len(expected) == 0 && len(actual) == 0 {
		return
	}
	if c.strictOrder {
		maxLen := len(expected)
		if len(actual) > maxLen {
			maxLen = len(actual)
		}
		for index := 0; index < maxLen; index++ {
			childPath := fmt.Sprintf("%s.children[%d]", path, index)
			if index >= len(expected) {
				c.extraNodes++
				c.addDiff(childPath, "node", "unexpected extra node", nil, snapshotLabel(actual[index]))
				continue
			}
			if index >= len(actual) {
				c.missingNodes++
				c.addDiff(childPath, "node", "missing expected node", snapshotLabel(expected[index]), nil)
				continue
			}
			c.compareNode(expected[index], actual[index], childPath, false)
		}
		return
	}
	used := make([]bool, len(actual))
	matchedIndices := []int{}
	for expectedIndex, exp := range expected {
		match := findMatchingActual(exp, actual, used)
		childPath := fmt.Sprintf("%s.children[%d]", path, expectedIndex)
		if match < 0 {
			c.missingNodes++
			c.addDiff(childPath, "node", "missing expected node", snapshotLabel(exp), nil)
			continue
		}
		used[match] = true
		matchedIndices = append(matchedIndices, match)
		c.compareNode(exp, actual[match], childPath, false)
	}
	for index, node := range actual {
		if used[index] {
			continue
		}
		c.extraNodes++
		c.addDiff(fmt.Sprintf("%s.children[extra:%d]", path, index), "node", "unexpected extra node", nil, snapshotLabel(node))
	}
	if c.siblingOrder {
		for index := 1; index < len(matchedIndices); index++ {
			if matchedIndices[index] < matchedIndices[index-1] {
				c.orderViolations++
				c.addDiff(path+".children", "order", "siblings are out of order", index-1, index)
				break
			}
		}
	}
}

func snapshotLabel(node layoutSnapshotNode) map[string]any {
	return map[string]any{"id": node.ID, "role": node.Role, "type": node.Type, "text": node.Text, "bounds": node.Bounds}
}

func snapshotIdentityKey(node layoutSnapshotNode) string {
	if node.ID != "" {
		return "id:" + node.ID
	}
	return fmt.Sprintf("tr:%s|%s|%s", node.Role, node.Type, node.Text)
}

func findMatchingActual(expected layoutSnapshotNode, actual []layoutSnapshotNode, used []bool) int {
	wantKey := snapshotIdentityKey(expected)
	for index, candidate := range actual {
		if used[index] {
			continue
		}
		if snapshotIdentityKey(candidate) == wantKey {
			return index
		}
	}
	// Anonymous container nodes often carry neither id nor text. Pair them
	// positionally among remaining nodes so structure remains comparable.
	if expected.ID == "" && expected.Role == "" && expected.Type == "" && expected.Text == "" {
		for index, candidate := range actual {
			if used[index] {
				continue
			}
			if candidate.ID == "" && candidate.Role == "" && candidate.Type == "" && candidate.Text == "" {
				return index
			}
		}
	}
	return -1
}

func layoutFactsJSON(facts layoutFacts) []byte {
	encoded, _ := json.Marshal(facts)
	return encoded
}

func layoutSnapshotEvidenceJSON(node *layoutSnapshotNode) []byte {
	if node == nil {
		return nil
	}
	encoded, _ := json.Marshal(node)
	return encoded
}

func (o *Orchestrator) checkLayout(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	request, err := decodeLayoutRequest(params)
	assertionExpected, _ := json.Marshal(params)
	assertion := rundirAssertion(id, "layout", json.RawMessage(assertionExpected), "")
	target := operationTarget("check.layout", params)
	if err != nil || id == "" {
		if err == nil {
			err = errors.New("LAYOUT_PARAMETERS_INVALID:obligationId")
		}
		assertion.Actual = err.Error()
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	observation, err := c.observeTree(ctx)
	if err != nil {
		err = fmt.Errorf("LAYOUT_OBSERVATION_UNAVAILABLE:%v", err)
		assertion.Actual = err.Error()
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	var evaluation layoutEvaluation
	if len(request.Rules) != 0 {
		evaluation = evaluateLayoutRules(observation, request)
	} else {
		expectedRaw := request.Snapshot
		if request.ExpectedSnapshotPath != "" {
			expectedRaw, err = readLayoutSnapshotFile(c, request.ExpectedSnapshotPath)
			if err != nil {
				evaluation = layoutEvaluation{Facts: layoutFacts{Mode: "snapshot", CoordinateSystem: request.CoordinateSpace}, Err: err}
			} else {
				evaluation = evaluateLayoutSnapshot(observation, request, expectedRaw)
			}
		} else {
			evaluation = evaluateLayoutSnapshot(observation, request, expectedRaw)
		}
	}
	if evaluation.Facts.Transform == nil {
		tr := layoutTransformFromViewport(observation.Viewport)
		evaluation.Facts.Transform = layoutTransformFacts(tr)
		evaluation.Facts.PhysicalSize = []float64{tr.PhysicalW, tr.PhysicalH}
		evaluation.Facts.LogicalSize = []float64{tr.LogicalW, tr.LogicalH}
	}
	if c != nil && c.device.Platform != "" {
		evaluation.Facts.RenderProfile = profileFromObservation(string(c.device.Platform), observation.Viewport, nil).key()
	}
	factsJSON := layoutFactsJSON(evaluation.Facts)
	assertion.Actual = string(factsJSON)
	evidenceRefs := []string{}
	if c != nil && c.o != nil && c.o.Evidence != nil {
		if item, putErr := c.putEvidence("layout-facts", factsJSON); putErr == nil {
			evidenceRefs = append(evidenceRefs, item.EvidenceID)
			evaluation.Facts.ObservationFacts = map[string]any{"factsEvidenceId": item.EvidenceID}
		}
		if evaluation.Facts.ActualSnapshot != nil {
			if body := layoutSnapshotEvidenceJSON(evaluation.Facts.ActualSnapshot); len(body) != 0 {
				if item, putErr := c.putEvidence("layout-snapshot", body); putErr == nil {
					evidenceRefs = append(evidenceRefs, item.EvidenceID)
				}
			}
		}
		if evaluation.Facts.ObservationFacts != nil {
			factsJSON = layoutFactsJSON(evaluation.Facts)
			assertion.Actual = string(factsJSON)
		}
	}
	if evaluation.Err != nil {
		result := typedCheckResult(c, id, "layout", "deterministic", "logical-tree", "fail")
		result.Message = evaluation.Err.Error()
		result.EvidenceRefs = evidenceRefs
		return stepOutcome{Target: target, Assertion: assertion, Err: failedCheckResultError{err: evaluation.Err, result: result}}
	}
	result := typedCheckResult(c, id, "layout", "deterministic", "logical-tree", "pass")
	result.EvidenceRefs = evidenceRefs
	return stepOutcome{Value: result, Target: target, Assertion: assertion}
}

func readLayoutSnapshotFile(c *cellRun, name string) ([]byte, error) {
	if c == nil || strings.TrimSpace(name) == "" {
		return nil, errors.New("LAYOUT_SNAPSHOT_PATH_INVALID")
	}
	candidates := []string{}
	if relative, err := workspacePath(c.inputsRoot, name); err == nil {
		candidates = append(candidates, filepath.Join(c.inputsRoot, filepath.FromSlash(relative)))
		if c.casePath != "" {
			caseRelative, caseErr := workspacePath(c.inputsRoot, filepath.ToSlash(filepath.Join(filepath.Dir(c.casePath), name)))
			if caseErr == nil {
				candidates = append(candidates, filepath.Join(c.inputsRoot, filepath.FromSlash(caseRelative)))
			}
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("LAYOUT_SNAPSHOT_PATH_ESCAPES_ROOT")
	}
	var lastErr error
	for _, path := range candidates {
		body, err := os.ReadFile(path)
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	if errors.Is(lastErr, os.ErrNotExist) {
		return nil, errors.New("LAYOUT_SNAPSHOT_NOT_FOUND")
	}
	return nil, errors.New("LAYOUT_SNAPSHOT_UNAVAILABLE")
}

var _ = reflect.DeepEqual
var _ = sort.Strings
