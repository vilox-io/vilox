package orchestrator

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestGoalContextPreservesVisibleHierarchyGeometryAndUnknownFields(t *testing.T) {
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
	state, err := goalDecisionState(observation, contracts.GoalRequest{Goal: "Find another section"}, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	tree := state["visibleTree"].([]contracts.UINode)
	list := tree[0].Children[0]
	if len(list.Children) != 2 || list.Scrollable == nil || !*list.Scrollable || !reflect.DeepEqual(list.Children[0].Bounds, []int64{10, 100, 390, 140}) || !reflect.DeepEqual(list.Children[1].Bounds, []int64{20, 600, 380, 700}) {
		t.Fatal("model lost the scroll container or actual clipped positions", tree)
	}
	if list.Children[0].Editable != nil || list.Children[1].Enabled || list.Children[1].Checked == nil || !*list.Children[1].Checked {
		t.Fatal("unknown editability or the actual disabled/checked state was changed", list.Children)
	}
	raw, err := json.Marshal(state)
	if err != nil || strings.Contains(string(raw), "hidden-route") || strings.Contains(string(raw), "unexplored-route") || strings.Contains(string(raw), "capture-") {
		t.Fatal("current context exposed hidden content or capture-local handles", string(raw), err)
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
	state, err := goalDecisionState(observation, contracts.GoalRequest{Goal: "Return, then change the account"}, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state["visibleText"], []string{"BACK", label, "Account settings", "Saving unavailable"}) {
		t.Fatal("decision context lost read-only text or claimed hidden content was visible", state)
	}
	withFutureOracle, err := goalDecisionState(observation, contracts.GoalRequest{Goal: "Return, then change the account", Until: []contracts.GoalCondition{
		{Selector: map[string]any{"id": "next-page-save-button"}, Condition: "visible", Expected: true},
	}}, publicActionHistory{})
	if err != nil || !reflect.DeepEqual(state, withFutureOracle) {
		t.Fatal("future completion selectors changed the current-page action judgment", withFutureOracle, err)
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
