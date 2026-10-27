package selector

import (
	"errors"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func scrollNode(id string, bounds []int64, children ...contracts.UINode) contracts.UINode {
	return contracts.UINode{NodeID: id, ID: id, Enabled: true, Visible: selectorBool(true), Bounds: bounds, Children: children}
}
func scrollCapture(nodes ...contracts.UINode) contracts.Observation {
	return contracts.Observation{Tree: nodes, TreeStructure: "hierarchical", TreeComplete: selectorBool(true), KeyboardVisible: selectorBool(false), Viewport: map[string]any{"physicalSize": []int64{400, 800}}, Projection: "combined"}
}
func TestScrollSurfaceNeverBorrowsOverlappingSiblingOrOtherPane(t *testing.T) {
	left := scrollNode("left", []int64{0, 100, 190, 500})
	left.Scrollable = selectorBool(true)
	right := scrollNode("right", []int64{0, 100, 190, 500}, scrollNode("end", []int64{0, 300, 190, 350}))
	right.Scrollable = selectorBool(true)
	observation := scrollCapture(left, right)
	query := map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "left"}, "locator": map[string]any{"id": "end"}}
	surface, err := ScrollTarget(observation, query, nil)
	if err != nil || surface.TargetVisible || surface.Signature == "" || !reflect.DeepEqual(surface.Bounds, left.Bounds) {
		t.Fatal("scope adopted sibling", surface, err)
	}
	if _, err = ScrollTarget(observation, map[string]any{"id": "missing"}, nil); err == nil || err.Error() != "LOCATOR_SCROLL_CONTAINER_AMBIGUOUS" {
		t.Fatal("independent panes guessed", err)
	}
	surface, err = ScrollTarget(observation, map[string]any{"id": "missing"}, map[string]any{"id": "left"})
	if err != nil || surface.Signature == "" {
		t.Fatal(surface, err)
	}
}
func TestScrollSurfaceHierarchyIsExplicitAndNestedTextIsNotIndependent(t *testing.T) {
	text := scrollNode("text", []int64{5, 120, 180, 160})
	text.Scrollable = selectorBool(true)
	outer := scrollNode("pane", []int64{0, 100, 190, 500}, text)
	outer.Scrollable = selectorBool(true)
	observation := scrollCapture(outer)
	surface, err := ScrollTarget(observation, map[string]any{"id": "missing"}, nil)
	if err != nil || !reflect.DeepEqual(surface.Bounds, outer.Bounds) {
		t.Fatal(surface, err)
	}
	observation.TreeStructure = "flat"
	if _, err = ScrollTarget(observation, map[string]any{"id": "missing"}, nil); !errors.Is(err, ErrHierarchyUnavailable) {
		t.Fatal("flat capture manufactured ancestry", err)
	}
	observation.Tree = []contracts.UINode{text, outer}
	observation.Tree[1].Children = nil
	if _, err = ScrollTarget(observation, map[string]any{"id": "missing"}, nil); err == nil || err.Error() != "LOCATOR_SCROLL_CONTAINER_AMBIGUOUS" {
		t.Fatal("flat capture guessed nesting", err)
	}
}
func TestScrollStructuralVisibilityAndClippingRemainNativeFacts(t *testing.T) {
	target := scrollNode("target", []int64{20, 200, 100, 240})
	wrapper := scrollNode("wrapper", []int64{0, 0, 400, 800}, target)
	wrapper.Visible = selectorBool(false)
	surface, err := ScrollTarget(scrollCapture(wrapper), map[string]any{"id": "target"}, nil)
	if err != nil || !surface.TargetVisible {
		t.Fatal("nonhittable structural node hid visible child", surface, err)
	}
	wrapper.Bounds = []int64{0, 0, 400, 100}
	surface, err = ScrollTarget(scrollCapture(wrapper), map[string]any{"id": "target"}, nil)
	if err != nil || surface.TargetVisible || surface.Signature != "" {
		t.Fatal("ancestor clipping ignored", surface, err)
	}
	target.Visible = selectorBool(false)
	surface, err = ScrollTarget(scrollCapture(target), map[string]any{"id": "target"}, nil)
	if err != nil || surface.TargetVisible {
		t.Fatal("bounds synthesized visibility", surface, err)
	}
}
func TestScrollOffscreenInnerUsesUsableTrueAncestor(t *testing.T) {
	target := scrollNode("target", []int64{0, 0, 0, 0})
	target.Visible = selectorBool(false)
	inner := scrollNode("inner", []int64{0, 0, 0, 0}, target)
	inner.Scrollable = selectorBool(true)
	outer := scrollNode("outer", []int64{0, 100, 300, 600}, inner)
	outer.Scrollable = selectorBool(true)
	surface, err := ScrollTarget(scrollCapture(outer), map[string]any{"id": "target"}, nil)
	if err != nil || !reflect.DeepEqual(surface.Bounds, outer.Bounds) || surface.Signature == "" {
		t.Fatal("unavailable inner prevented genuine ancestor scroll", surface, err)
	}
}
func TestScrollSurfaceStabilityKeepsGeometryKeyboardAndNotNodeIDsOrText(t *testing.T) {
	child := scrollNode("child", []int64{20, 120, 100, 150})
	parent := scrollNode("pane", []int64{0, 100, 300, 600}, child)
	parent.Scrollable = selectorBool(true)
	observation := scrollCapture(parent)
	first, err := ScrollTarget(observation, map[string]any{"id": "missing"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	observation.Tree[0].NodeID = "different-capture-address"
	observation.Tree[0].Children[0].NodeID = "other-address"
	observation.Tree[0].Children[0].Text = "unrelated text changed"
	second, err := ScrollTarget(observation, map[string]any{"id": "missing"}, nil)
	if err != nil || second.Signature != first.Signature {
		t.Fatal("capture-local/text instability", err)
	}
	observation.KeyboardVisible = selectorBool(true)
	third, _ := ScrollTarget(observation, map[string]any{"id": "missing"}, nil)
	if third.Signature == first.Signature {
		t.Fatal("keyboard change omitted")
	}
	observation.KeyboardVisible = nil
	if _, err := ScrollTarget(observation, map[string]any{"id": "missing"}, nil); err == nil || err.Error() != "KEYBOARD_STATE_UNAVAILABLE" {
		t.Fatal("unknown keyboard guessed", err)
	}
}
func TestScrollCompoundScopeRequiresEveryUnionBranchBounded(t *testing.T) {
	pane := scrollNode("pane", []int64{0, 100, 300, 600})
	pane.Scrollable = selectorBool(true)
	scoped := map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "pane"}, "locator": map[string]any{"id": "missing"}}
	union := map[string]any{"kind": "or", "locators": []any{scoped, map[string]any{"id": "other"}}}
	if _, err := ScrollTarget(scrollCapture(pane), union, nil); err == nil || err.Error() != "LOCATOR_SCROLL_CONTAINER_AMBIGUOUS" {
		t.Fatal("partially bounded union adopted one pane", err)
	}
	conjunction := map[string]any{"kind": "and", "locators": []any{scoped, map[string]any{"text": "missing"}}}
	if surface, err := ScrollTarget(scrollCapture(pane), conjunction, nil); err != nil || surface.Signature == "" {
		t.Fatal("necessary conjunction scope lost", surface, err)
	}
}
func TestScrollVisibleTargetDoesNotNeedBroaderAncestorUniqueness(t *testing.T) {
	left := scrollNode("left", []int64{0, 100, 190, 500}, scrollNode("end", []int64{0, 300, 190, 350}))
	left.ID = "pane"
	right := scrollNode("right", []int64{210, 100, 400, 500})
	right.ID = "pane"
	query := map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "pane"}, "locator": map[string]any{"id": "end"}}
	surface, err := ScrollTarget(scrollCapture(left, right), query, nil)
	if err != nil || !surface.TargetVisible {
		t.Fatal("complete target unnecessarily resolved unique broader scope", surface, err)
	}
}

func TestScrollSurfaceUsesKnownAxisWithoutGuessingMissingGeometry(t *testing.T) {
	pane := scrollNode("pane", []int64{0, 100, 300, 600}, scrollNode("target", []int64{300, 200, 300, 250}))
	pane.Scrollable = selectorBool(true)
	pane.Children[0].Visible = selectorBool(false)
	for _, container := range []any{nil, map[string]any{"id": "pane"}} {
		surface, err := ScrollTarget(scrollCapture(pane), map[string]any{"id": "target"}, container)
		if err != nil || surface.AllowsScroll("up") || surface.AllowsScroll("down") || !surface.AllowsScroll("left") || !surface.AllowsScroll("right") {
			t.Fatal("vertical movement cannot reveal a horizontally clipped target", surface, err)
		}
	}
	pane.Children[0].Bounds = []int64{100, 600, 150, 600}
	surface, err := ScrollTarget(scrollCapture(pane), map[string]any{"id": "target"}, nil)
	if err != nil || !surface.AllowsScroll("up") || !surface.AllowsScroll("down") || surface.AllowsScroll("left") || surface.AllowsScroll("right") {
		t.Fatal("horizontal movement cannot reveal a vertically clipped target", surface, err)
	}
	for _, bounds := range [][]int64{nil, {0, 0, 0, 0}} {
		surface := ScrollSurface{Bounds: pane.Bounds, TargetBounds: bounds}
		for _, direction := range []string{"up", "down", "left", "right"} {
			if !surface.AllowsScroll(direction) {
				t.Fatal("unknown target geometry invented an axis", surface, direction)
			}
		}
	}
}
