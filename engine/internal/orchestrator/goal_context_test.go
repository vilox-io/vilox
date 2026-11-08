package orchestrator

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestGoalContextPreservesNativeVisibleHierarchyGeometryAndUnknownFields(t *testing.T) {
	yes, no := true, false
	role := "checkbox"
	observation := contracts.Observation{Projection: contracts.ObserveTree, TreeStructure: "hierarchical", TreeComplete: &yes,
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree: []contracts.UINode{{NodeID: "capture-root", ID: "page", Enabled: true, Visible: &yes, Bounds: []int64{0, 0, 400, 800},
			Children: []contracts.UINode{{NodeID: "capture-list", ID: "items", Visible: &yes, Bounds: []int64{10, 100, 390, 700}, Scrollable: &yes, Enabled: true,
				Children: []contracts.UINode{
					{NodeID: "capture-first", ID: "above", Text: "Earlier content", Visible: &yes, Bounds: []int64{0, 80, 400, 140}, Enabled: true},
					{NodeID: "capture-selected", ID: "selection", Text: "Enabled", Visible: &yes, Bounds: []int64{20, 600, 380, 750}, Checked: &yes, Role: &role, Enabled: false},
					{NodeID: "capture-hidden", ID: "hidden-route", Text: "Not currently visible", Bounds: []int64{0, 200, 400, 250}, Visible: &no},
					{NodeID: "capture-outside", ID: "unexplored-route", Text: "Outside this scroll container", Visible: &yes, Bounds: []int64{20, 720, 380, 760}, Enabled: true},
				}},
			}},
		}}
	state, err := goalDecisionState(observation, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	tree := state["visibleTree"].([]contracts.UINode)
	list := tree[0].Children[0]
	if len(list.Children) != 3 || list.Scrollable == nil || !*list.Scrollable || !reflect.DeepEqual(list.Children[0].Bounds, []int64{0, 80, 400, 140}) || !reflect.DeepEqual(list.Children[1].Bounds, []int64{20, 600, 380, 750}) || !reflect.DeepEqual(list.Children[2].Bounds, []int64{20, 720, 380, 760}) {
		t.Fatal("model lost native visibility or treated AX ancestry as a clipping region", tree)
	}
	if list.Children[0].Editable != nil || list.Children[1].Enabled || list.Children[1].Checked == nil || !*list.Children[1].Checked {
		t.Fatal("unknown editability or the actual disabled/checked state was changed", list.Children)
	}
	raw, err := json.Marshal(state)
	if err != nil || strings.Contains(string(raw), "capture-") {
		t.Fatal("current context exposed capture-local handles", string(raw), err)
	}
	unshown := state["unshownElements"].([]goalUnshownElement)
	if len(unshown) != 1 {
		t.Fatal("captured nonvisible routes were dropped", unshown)
	}
	original := observation.Tree[0].Children[0].Children[2]
	original.NodeID = ""
	if !reflect.DeepEqual(unshown[0].Node, original) || !reflect.DeepEqual(unshown[0].AncestorIDs, []string{"page", "items"}) {
		t.Fatal("read-only facts invented geometry, visibility or scroll ancestry", unshown[0], original)
	}
	if observation.Tree[0].NodeID != "capture-root" || !reflect.DeepEqual(observation.Tree[0].Children[0].Children[0].Bounds, []int64{0, 80, 400, 140}) {
		t.Fatal("model presentation changed the native observation")
	}
}

func TestGoalKeepsVisibleTextSeparateFromAccessibilityLabelsAndActions(t *testing.T) {
	yes, no := true, false
	label := "navigation-control"
	observation := contracts.Observation{
		Projection: contracts.ObserveTree, TreeStructure: "hierarchical", TreeComplete: &yes,
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree: []contracts.UINode{{NodeID: "root", Bounds: []int64{0, 0, 400, 800}, Visible: &yes, Enabled: true,
			Children: []contracts.UINode{
				{NodeID: "back", ID: "back-control", Text: "BACK", Label: &label, Bounds: []int64{0, 0, 400, 50}, Visible: &yes, Enabled: true, Clickable: true},
				{NodeID: "heading", Text: "Account settings", Bounds: []int64{0, 50, 400, 100}, Visible: &yes, Enabled: true},
				{NodeID: "duplicate", Text: "Account settings", Bounds: []int64{0, 100, 400, 150}, Visible: &yes, Enabled: true},
				{NodeID: "disabled", Text: "Saving unavailable", Bounds: []int64{0, 150, 400, 200}, Visible: &yes, Enabled: false, Clickable: true},
				{NodeID: "hidden", Text: "Hidden text", Bounds: []int64{0, 200, 400, 250}, Visible: &no, Enabled: true},
				{NodeID: "offscreen", Text: "Outside viewport", Bounds: []int64{0, 900, 400, 950}, Visible: &yes, Enabled: true},
			},
		}},
	}
	state, err := goalDecisionState(observation, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state["visibleText"], []string{"BACK", label, "Account settings", "Saving unavailable"}) {
		t.Fatal("decision context lost read-only text or claimed hidden content was visible", state)
	}
	candidates, err := goalCandidates(observation, contracts.GoalRequest{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	taps := 0
	for _, candidate := range candidates {
		if candidate.Operation != "tap" {
			continue
		}
		taps++
		if candidate.Selector["id"] != "back-control" || !strings.Contains(candidate.Description, `text="BACK"`) || !strings.Contains(candidate.Description, `label="navigation-control"`) {
			t.Fatal("visible text was replaced by an accessibility label or a read-only node became an action", candidate)
		}
	}
	if taps != 1 {
		t.Fatal("unexpected actionable domain", candidates)
	}
}

func TestUnshownElementsRetainKnownZeroBoundsWithoutAuthorizingTargets(t *testing.T) {
	yes, no := true, false
	label := "Hidden destination"
	observation := contracts.Observation{Projection: contracts.ObserveTree, TreeStructure: "hierarchical", TreeComplete: &yes,
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree: []contracts.UINode{{ID: "scroll", NodeID: "current-list", Visible: &yes, Enabled: true, Scrollable: &yes, Bounds: []int64{0, 0, 400, 800}, Children: []contracts.UINode{
			{NodeID: "unshown-wrapper", Visible: &no, Bounds: []int64{0, 0, 0, 0}, Children: []contracts.UINode{
				{ID: "destination", NodeID: "unusable-target", Text: "Destination", Label: &label, Visible: &no, Enabled: true, Clickable: true, Bounds: []int64{0, 0, 0, 0}},
			}},
		}}}}
	state, err := goalDecisionState(observation, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	unshown := state["unshownElements"].([]goalUnshownElement)
	if len(unshown) != 1 || unshown[0].Node.ID != "destination" || unshown[0].Node.Visible == nil || *unshown[0].Node.Visible ||
		unshown[0].Node.NodeID != "" || !reflect.DeepEqual(unshown[0].Node.Bounds, []int64{0, 0, 0, 0}) || !reflect.DeepEqual(unshown[0].AncestorIDs, []string{"scroll"}) {
		t.Fatal("unshown source facts lost or promoted into a claimed position", unshown)
	}
	candidates, err := goalCandidates(observation, contracts.GoalRequest{}, []string{"Back"})
	if err != nil {
		t.Fatal(err)
	}
	back := false
	for _, candidate := range candidates {
		if candidate.Operation == "tap" {
			t.Fatal("unshown source fact became an actionable target", candidate)
		}
		if candidate.Operation == "key" && candidate.Key == "Back" {
			back = true
			if !strings.Contains(candidate.Description, "leave the App") || !strings.Contains(candidate.Description, "destination is not known") {
				t.Fatal("Back semantics claim a known return route", candidate)
			}
		}
	}
	if !back {
		t.Fatal("system Back was globally removed instead of described")
	}
}
