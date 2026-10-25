package orchestrator

import (
	"fmt"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestGoalProgressIgnoresCaptureLocalIdentityAndDetectsRepeatedEdges(t *testing.T) {
	complete := true
	observation := contracts.Observation{TreeComplete: &complete, ObsID: "first", CaptureSeq: "1", Projection: contracts.ObserveTree, TreeStructure: "hierarchical", AppContext: "app",
		Tree: []contracts.UINode{{NodeID: "first-node", ID: "add", Text: "Add", Enabled: true, Bounds: []int64{0, 0, 100, 100}}}}
	progress := goalProgress{}
	if err := progress.advance(observation, "tap", map[string]any{"selector": map[string]any{"nodeId": "first-node"}}); err != nil {
		t.Fatal(err)
	}
	observation.ObsID, observation.CaptureSeq, observation.Tree[0].NodeID = "later", "2", "new-node"
	if err := progress.advance(observation, "tap", map[string]any{"selector": map[string]any{"nodeId": "new-node"}}); err == nil || err.Error() != "GOAL_NO_PROGRESS" {
		t.Fatal("new capture authorized the same state/action edge", err)
	}
	// The selected button is unchanged, but the result counter advances. This
	// is meaningful progress, so repeated taps in a real counter task can proceed.
	observation.Tree = append(observation.Tree, contracts.UINode{NodeID: "counter", ID: "count", Text: "1"})
	for index := range 301 {
		observation.Tree[1].Text = fmt.Sprint(index)
		if err := progress.advance(observation, "tap", map[string]any{"selector": map[string]any{"id": "add"}}); err != nil {
			t.Fatal("changing goal state was capped by a call quota", index, err)
		}
	}
}

func TestGoalWaitCannotRepeatForeverWithoutObservableProgress(t *testing.T) {
	progress := goalProgress{}
	complete := true
	observation := contracts.Observation{TreeComplete: &complete, Projection: contracts.ObserveTree, TreeStructure: "hierarchical", AppContext: "app", Tree: []contracts.UINode{}}
	if err := progress.advance(observation, "wait", nil); err != nil {
		t.Fatal(err)
	}
	if err := progress.advance(observation, "wait", nil); err == nil || err.Error() != "GOAL_NO_PROGRESS" {
		t.Fatal(err)
	}
}

func TestUnknownSemanticStateCannotBeReportedAsNoProgress(t *testing.T) {
	for _, observation := range []contracts.Observation{
		{Projection: contracts.ObservePixels},
		{Projection: contracts.ObserveTree, TreeStructure: "hierarchical"},
	} {
		progress := goalProgress{}
		for range 2 {
			if err := progress.advance(observation, "wait", nil); err != nil {
				t.Fatal("unknown semantic state was treated as unchanged", err)
			}
		}
	}
}
