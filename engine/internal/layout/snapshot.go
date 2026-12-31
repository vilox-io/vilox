package layout

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Snapshot comparison uses stable semantic fields and logical geometry. Later
// optional fields are compared only when present in the expected snapshot.
type SnapshotNode struct {
	ID         string         `json:"id,omitempty"`
	Role       string         `json:"role,omitempty"`
	Type       string         `json:"type,omitempty"`
	Text       string         `json:"text,omitempty"`
	Visible    *bool          `json:"visible,omitempty"`
	Bounds     []float64      `json:"bounds"`
	Children   []SnapshotNode `json:"children,omitempty"`
	ignoreText bool
	textKnown  bool
}

type snapshotInput struct {
	ID       *string         `json:"id"`
	Role     *string         `json:"role"`
	Type     *string         `json:"type"`
	Text     *string         `json:"text"`
	Visible  *bool           `json:"visible"`
	Bounds   *[]float64      `json:"bounds"`
	Children []snapshotInput `json:"children"`
}

func snapshotFromInput(input snapshotInput) (SnapshotNode, error) {
	node := SnapshotNode{Visible: input.Visible}
	if input.Bounds != nil {
		if len(*input.Bounds) != 4 {
			return SnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
		}
		node.Bounds = append([]float64(nil), (*input.Bounds)...)
		for _, value := range node.Bounds {
			if !finite(value) {
				return SnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
			}
		}
		if node.Bounds[2] < node.Bounds[0] || node.Bounds[3] < node.Bounds[1] {
			return SnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:bounds")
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
	node.Children = make([]SnapshotNode, 0, len(input.Children))
	for _, child := range input.Children {
		parsed, err := snapshotFromInput(child)
		if err != nil {
			return SnapshotNode{}, err
		}
		node.Children = append(node.Children, parsed)
	}
	return node, nil
}

func parseSnapshotJSON(raw []byte) (SnapshotNode, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return SnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:json")
	}
	if nested, ok := object["root"]; ok {
		raw = nested
	} else if nested, ok := object["snapshot"]; ok {
		raw = nested
	}
	var input snapshotInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return SnapshotNode{}, errors.New("LAYOUT_SNAPSHOT_INVALID:json")
	}
	return snapshotFromInput(input)
}

func nodeType(node contracts.UINode) string {
	if node.TypeName != "" {
		return node.TypeName
	}
	return node.Class
}

func nodeFieldUnavailable(node contracts.UINode, field string) bool {
	for _, candidate := range node.UnavailableFields {
		if candidate == field {
			return true
		}
	}
	return false
}

func normalizeSnapshot(scoped scope, request Request) (SnapshotNode, map[string]bool, error) {
	ignoreNodes := map[string]bool{}
	for index, selector := range request.IgnoreSelectors {
		nodes, err := resolveScopedSelector(scoped.observation, selector, fmt.Sprintf("ignoreSelectors[%d]", index))
		if err != nil {
			return SnapshotNode{}, nil, err
		}
		for _, node := range nodes {
			ignoreNodes[node.NodeID] = true
		}
	}
	ignoreTextNodes := map[string]bool{}
	for index, selector := range request.IgnoreTextSelectors {
		nodes, err := resolveScopedSelector(scoped.observation, selector, fmt.Sprintf("ignoreTextSelectors[%d]", index))
		if err != nil {
			return SnapshotNode{}, nil, err
		}
		for _, node := range nodes {
			ignoreTextNodes[node.NodeID] = true
		}
	}
	var convert func(nodes []contracts.UINode, inheritedIgnore bool, inheritedIgnoreText bool) ([]SnapshotNode, map[string]bool, error)
	convert = func(nodes []contracts.UINode, inheritedIgnore bool, inheritedIgnoreText bool) ([]SnapshotNode, map[string]bool, error) {
		out := []SnapshotNode{}
		ignoredKeys := map[string]bool{}
		for _, node := range nodes {
			if inheritedIgnore || ignoreNodes[node.NodeID] {
				if node.ID != "" {
					ignoredKeys["id:"+node.ID] = true
				}
				continue
			}
			physical, ok := physicalBounds(node.Bounds)
			if !ok {
				return nil, nil, fmt.Errorf("LAYOUT_FACT_UNAVAILABLE:bounds:%s", node.NodeID)
			}
			coordinateBox := boxToCoordinates(physical, scoped.transform, request.CoordinateSpace)
			item := SnapshotNode{
				ID:         node.ID,
				Role:       "",
				Type:       nodeType(node),
				Bounds:     []float64{coordinateBox.Left, coordinateBox.Top, coordinateBox.Right, coordinateBox.Bottom},
				Visible:    node.Visible,
				ignoreText: inheritedIgnoreText || ignoreTextNodes[node.NodeID],
				textKnown:  !nodeFieldUnavailable(node, "text"),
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
	roots, ignoredKeys, err := convert(scoped.tree, false, false)
	if err != nil {
		return SnapshotNode{}, nil, err
	}
	if len(roots) == 1 {
		return roots[0], ignoredKeys, nil
	}
	physical := [4]float64{0, 0, scoped.transform.PhysicalW, scoped.transform.PhysicalH}
	if physical[2] == 0 && physical[3] == 0 && scoped.transform.LogicalW > 0 && scoped.transform.LogicalH > 0 {
		physical = [4]float64{0, 0, scoped.transform.LogicalW * scoped.transform.ScaleX, scoped.transform.LogicalH * scoped.transform.ScaleY}
	}
	logical := boxToCoordinates(box{Left: physical[0], Top: physical[1], Right: physical[2], Bottom: physical[3]}, scoped.transform, request.CoordinateSpace)
	return SnapshotNode{Bounds: []float64{logical.Left, logical.Top, logical.Right, logical.Bottom}, Children: roots, textKnown: true}, ignoredKeys, nil
}

func filterExpectedIgnored(node SnapshotNode, ignored map[string]bool) SnapshotNode {
	filteredChildren := []SnapshotNode{}
	for _, child := range node.Children {
		if child.ID != "" && ignored["id:"+child.ID] {
			continue
		}
		filtered := filterExpectedIgnored(child, ignored)
		filteredChildren = append(filteredChildren, filtered)
	}
	node.Children = filteredChildren
	return node
}

func EvaluateSnapshot(observation contracts.Observation, request Request, expectedRaw []byte) Evaluation {
	scoped, err := scopeFor(observation, request.Root)
	facts := Facts{
		Mode:             "snapshot",
		CoordinateSystem: request.CoordinateSpace,
		Transform:        transformFacts(scoped.transform),
		PhysicalSize:     []float64{scoped.transform.PhysicalW, scoped.transform.PhysicalH},
		LogicalSize:      []float64{scoped.transform.LogicalW, scoped.transform.LogicalH},
		Tolerance:        request.Tolerance,
	}
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return Evaluation{Facts: facts, Err: err}
	}
	expected, err := parseSnapshotJSON(expectedRaw)
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return Evaluation{Facts: facts, Err: err}
	}
	actual, ignoredKeys, err := normalizeSnapshot(scoped, request)
	if err != nil {
		facts.UnavailableReasons = []string{err.Error()}
		return Evaluation{Facts: facts, Err: err}
	}
	if len(ignoredKeys) != 0 {
		expected = filterExpectedIgnored(expected, ignoredKeys)
	}
	compareText := true
	if request.CompareText != nil {
		compareText = *request.CompareText
	}
	comparison := snapshotComparison{
		compareText:  compareText,
		tolerance:    request.Tolerance,
		strictOrder:  request.StrictOrder,
		siblingOrder: request.SiblingOrder,
	}
	comparison.compareNode(expected, actual, "$")
	facts.Differences = comparison.differences
	facts.ExtraNodes = comparison.extraNodes
	facts.MissingNodes = comparison.missingNodes
	facts.ActualSnapshot = cloneSnapshotPointer(actual)
	facts.ExpectedSnapshot = cloneSnapshotPointer(expected)
	overBudget := comparison.extraNodes > request.MaxExtraNodes || comparison.missingNodes > request.MaxMissingNodes
	// Added and missing nodes stay in the evidence even when tolerated.
	if overBudget || slices.ContainsFunc(facts.Differences, func(diff Difference) bool { return diff.Field != "node" }) {
		summary := fmt.Sprintf("differences=%d extra=%d missing=%d", len(comparison.differences), comparison.extraNodes, comparison.missingNodes)
		facts.UnavailableReasons = []string{"LAYOUT_SNAPSHOT_MISMATCH:" + summary}
		return Evaluation{Facts: facts, Err: fmt.Errorf("LAYOUT_SNAPSHOT_MISMATCH:%s", summary)}
	}
	return Evaluation{Facts: facts}
}

func UnavailableSnapshot(observation contracts.Observation, coordinateSpace string, err error) Evaluation {
	tr := transformFromViewport(observation.Viewport)
	return Evaluation{
		Facts: Facts{
			Mode:             "snapshot",
			CoordinateSystem: coordinateSpace,
			Transform:        transformFacts(tr),
			PhysicalSize:     []float64{tr.PhysicalW, tr.PhysicalH},
			LogicalSize:      []float64{tr.LogicalW, tr.LogicalH},
		},
		Err: err,
	}
}

func cloneSnapshotPointer(node SnapshotNode) *SnapshotNode {
	copied := cloneSnapshot(node)
	return &copied
}

func cloneSnapshot(node SnapshotNode) SnapshotNode {
	out := node
	out.Bounds = append([]float64(nil), node.Bounds...)
	out.Children = make([]SnapshotNode, len(node.Children))
	for index, child := range node.Children {
		out.Children[index] = cloneSnapshot(child)
	}
	return out
}

type snapshotComparison struct {
	compareText  bool
	tolerance    float64
	strictOrder  bool
	siblingOrder bool
	extraNodes   int
	missingNodes int
	differences  []Difference
}

func (c *snapshotComparison) addDiff(path, field, reason string, expected, actual any) {
	c.differences = append(c.differences, Difference{Path: path, Field: field, Reason: reason, Expected: expected, Actual: actual})
}

func (c *snapshotComparison) compareNode(expected, actual SnapshotNode, path string) {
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
	c.compareChildren(expected.Children, actual.Children, path)
}

func (c *snapshotComparison) compareChildren(expected, actual []SnapshotNode, path string) {
	if len(expected) == 0 && len(actual) == 0 {
		return
	}
	// With an insertion or removal, compare the order of the retained
	// siblings. Pairing by absolute index would shift every following node.
	if c.strictOrder && len(expected) == len(actual) {
		for index, child := range expected {
			c.compareNode(child, actual[index], fmt.Sprintf("%s.children[%d]", path, index))
		}
		return
	}
	used := make([]bool, len(actual))
	matchedIndices := []int{}
	for expectedIndex, exp := range expected {
		match := c.findMatchingActual(exp, actual, used)
		childPath := fmt.Sprintf("%s.children[%d]", path, expectedIndex)
		if match < 0 {
			c.missingNodes += snapshotNodeCount(exp)
			c.addDiff(childPath, "node", "missing expected node", snapshotLabel(exp), nil)
			continue
		}
		used[match] = true
		matchedIndices = append(matchedIndices, match)
		c.compareNode(exp, actual[match], childPath)
	}
	for index, node := range actual {
		if used[index] {
			continue
		}
		c.extraNodes += snapshotNodeCount(node)
		c.addDiff(fmt.Sprintf("%s.children[extra:%d]", path, index), "node", "unexpected extra node", nil, snapshotLabel(node))
	}
	if c.strictOrder || c.siblingOrder {
		for index := 1; index < len(matchedIndices); index++ {
			if matchedIndices[index] < matchedIndices[index-1] {
				c.addDiff(path+".children", "order", "siblings are out of order", index-1, index)
				break
			}
		}
	}
}

func snapshotLabel(node SnapshotNode) map[string]any {
	return map[string]any{"id": node.ID, "role": node.Role, "type": node.Type, "text": node.Text, "bounds": node.Bounds}
}

func snapshotNodeCount(node SnapshotNode) int {
	count := 1
	for _, child := range node.Children {
		count += snapshotNodeCount(child)
	}
	return count
}

func (c *snapshotComparison) findMatchingActual(expected SnapshotNode, actual []SnapshotNode, used []bool) int {
	first := -1
	for index, candidate := range actual {
		if used[index] || candidate.ID != expected.ID {
			continue
		}
		if expected.ID != "" {
			return index
		}
		if candidate.Role != expected.Role || candidate.Type != expected.Type {
			continue
		}
		// Prefer exact text when it matters. A renamed node still needs a
		// field comparison, even if the node budgets allow a substitution.
		if !c.compareText || candidate.ignoreText || !expected.textKnown || expected.Text == candidate.Text {
			return index
		}
		if first < 0 {
			first = index
		}
	}
	return first
}
