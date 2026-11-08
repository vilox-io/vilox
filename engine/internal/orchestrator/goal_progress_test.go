package orchestrator

import (
	"encoding/json"
	"fmt"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func availableProgressActions(t *testing.T, progress *goalProgress, observation contracts.Observation, actions []goalCandidate) []goalCandidate {
	t.Helper()
	state, err := goalDecisionState(observation, publicActionHistory{})
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := progress.available(observation, contracts.WebInspection{}, contracts.GoalRequest{}, actions, state)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestGoalProgressIgnoresCaptureIdentityAndExcludesOnlyObservedNoOp(t *testing.T) {
	yes := true
	observation := contracts.Observation{TreeComplete: &yes, ObsID: "first", CaptureSeq: "1", Projection: contracts.ObserveTree, TreeStructure: "hierarchical", AppContext: "app",
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree:     []contracts.UINode{{NodeID: "first-node", ID: "add", Text: "Add", Enabled: true, Visible: &yes, Bounds: []int64{0, 0, 100, 100}}}}
	actions := goalActions([]goalCandidate{{Operation: "tap", Description: "Tap Add", Selector: map[string]any{"id": "add"}}}, contracts.GoalRequest{})
	progress := goalProgress{}
	first := availableProgressActions(t, &progress, observation, actions)
	if err := progress.advance(first[0].edge, first[0].Description); err != nil {
		t.Fatal(err)
	}
	observation.ObsID, observation.CaptureSeq, observation.Tree[0].NodeID = "later", "2", "new-node"
	if next := availableProgressActions(t, &progress, observation, actions); len(next) != 0 {
		t.Fatal("new capture authorized an observed no-op", next)
	}
	if err := progress.advance(first[0].edge, first[0].Description); err == nil || err.Error() != "GOAL_NO_PROGRESS" {
		t.Fatal("exhausted edge admitted", err)
	}
	// A changing counter is real progress, with no call quota.
	observation.Tree = append(observation.Tree, contracts.UINode{NodeID: "counter", ID: "count", Visible: &yes, Bounds: []int64{0, 100, 100, 200}})
	for index := range 301 {
		observation.Tree[1].Text = fmt.Sprint(index)
		next := availableProgressActions(t, &progress, observation, actions)
		if len(next) != 1 {
			t.Fatal("changing state was capped", index, next)
		}
		if err := progress.advance(next[0].edge, next[0].Description); err != nil {
			t.Fatal(index, err)
		}
	}
}

func TestGoalProductiveRoutesRemainAvailableForBacktracking(t *testing.T) {
	yes := true
	observation := contracts.Observation{TreeComplete: &yes, Projection: contracts.ObserveTree, TreeStructure: "hierarchical", AppContext: "app",
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree:     []contracts.UINode{{NodeID: "list", ID: "list", Enabled: true, Visible: &yes, Scrollable: &yes, Bounds: []int64{0, 0, 400, 800}}}}
	actions := goalActions([]goalCandidate{{Operation: "scroll", Description: "Scroll list", Selector: map[string]any{"id": "list"}}}, contracts.GoalRequest{})
	progress := goalProgress{}
	screens := []string{"Middle content", "Bottom content", "Middle content", "Bottom content", "Middle content"}
	directions := []string{"up", "down", "up", "down"}
	for index, text := range screens {
		observation.Tree[0].Text = text
		next := availableProgressActions(t, &progress, observation, actions)
		if len(next) != 4 {
			t.Fatal("productive navigation route was removed", index, next)
		}
		if index == len(directions) {
			break
		}
		for _, action := range next {
			if action.Params["direction"] == directions[index] {
				if err := progress.advance(action.edge, action.Description); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if len(progress.observed) != 4 {
		t.Fatal(progress.observed)
	}
	for index, step := range progress.observed {
		var before, after struct {
			VisibleText []string `json:"visibleText"`
		}
		if err := json.Unmarshal(progress.scenes[step.BeforeScene], &before); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(progress.scenes[step.AfterScene], &after); err != nil {
			t.Fatal(err)
		}
		if step.SemanticChange != "changed" || len(before.VisibleText) != 1 || before.VisibleText[0] != screens[index] ||
			len(after.VisibleText) != 1 || after.VisibleText[0] != screens[index+1] {
			t.Fatal("model history lost actual before/after content", index, step)
		}
	}
}

func TestGoalTransitionsRetainUnshownSourceFactsWithoutInventingDirection(t *testing.T) {
	yes, no := true, false
	observation := contracts.Observation{Projection: contracts.ObserveTree, TreeStructure: "hierarchical", TreeComplete: &yes, AppContext: "app",
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree: []contracts.UINode{{ID: "list", NodeID: "list-now", Text: "First page", Visible: &yes, Enabled: true, Scrollable: &yes, Bounds: []int64{0, 0, 400, 800},
			Children: []contracts.UINode{{ID: "destination", NodeID: "hidden-now", Text: "Destination", Visible: &no, Clickable: true, Enabled: true, Bounds: []int64{0, 0, 0, 0}}}}}}
	actions := goalActions([]goalCandidate{{Operation: "scroll", Description: "Scroll list", Selector: map[string]any{"id": "list"}}}, contracts.GoalRequest{})
	progress := goalProgress{}
	first := availableProgressActions(t, &progress, observation, actions)
	if err := progress.advance(first[0].edge, first[0].Description); err != nil {
		t.Fatal(err)
	}
	observation.Tree[0].Text = "Second page"
	if next := availableProgressActions(t, &progress, observation, actions); len(next) != 4 {
		t.Fatal("unshown facts incorrectly restricted productive scroll directions", next)
	}
	transition := progress.observed[0]
	var before, after struct {
		UnshownElements []goalUnshownElement `json:"unshownElements"`
	}
	if err := json.Unmarshal(progress.scenes[transition.BeforeScene], &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(progress.scenes[transition.AfterScene], &after); err != nil {
		t.Fatal(err)
	}
	if len(before.UnshownElements) != 1 || len(after.UnshownElements) != 1 || transition.SemanticChange != "changed" ||
		before.UnshownElements[0].Node.ID != "destination" || after.UnshownElements[0].Node.NodeID != "" {
		t.Fatal("actual navigation history discarded its source facts", transition)
	}
}

func TestGoalWaitCannotRepeatForeverWithoutObservableProgress(t *testing.T) {
	yes := true
	observation := contracts.Observation{TreeComplete: &yes, Projection: contracts.ObserveTree, TreeStructure: "hierarchical", AppContext: "app",
		Viewport: map[string]any{"physicalSize": []int64{400, 800}}, Tree: []contracts.UINode{}}
	actions := goalActions([]goalCandidate{{Operation: "wait", Description: "Wait for condition"}}, contracts.GoalRequest{})
	progress := goalProgress{}
	first := availableProgressActions(t, &progress, observation, actions)
	if err := progress.advance(first[0].edge, first[0].Description); err != nil {
		t.Fatal(err)
	}
	if next := availableProgressActions(t, &progress, observation, actions); len(next) != 0 {
		t.Fatal(next)
	}
}

func TestUnknownSemanticStateCannotBeReportedAsNoProgress(t *testing.T) {
	for _, projection := range []contracts.ObservationProjection{contracts.ObservePixels, contracts.ObserveTree} {
		observation := contracts.Observation{Projection: projection, TreeStructure: "hierarchical", AppContext: "app",
			Viewport: map[string]any{"physicalSize": []int64{400, 800}}, Tree: []contracts.UINode{}}
		actions := goalActions([]goalCandidate{{Operation: "wait", Description: "Wait for condition"}}, contracts.GoalRequest{})
		progress := goalProgress{}
		for range 2 {
			next := availableProgressActions(t, &progress, observation, actions)
			if len(next) != 1 {
				t.Fatal("unknown state was treated as unchanged", next)
			}
			if err := progress.advance(next[0].edge, next[0].Description); err != nil {
				t.Fatal(err)
			}
		}
		if len(progress.observed) != 1 || progress.observed[0].SemanticChange != "unavailable" {
			t.Fatal(progress.observed)
		}
	}
}
