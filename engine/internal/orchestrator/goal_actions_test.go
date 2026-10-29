package orchestrator

import (
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestGoalActionsIncludeDirectionAndExactInputInOneChoice(t *testing.T) {
	request := contracts.GoalRequest{Inputs: map[string]contracts.GoalInput{
		"replace": {Text: "Unicode 值 +/?", Replace: true},
		"append":  {Text: " append", Replace: false},
	}, Web: contracts.GoalWebScope{URL: "https://example.test", RootPath: []contracts.WebRoot{}}}
	actions := goalActions([]goalCandidate{
		{Operation: "scroll", Description: "scroll list", Selector: map[string]any{"id": "list"}},
		{Operation: "type", Description: "type field", Selector: map[string]any{"id": "field"}},
		{Operation: "web.fill", Description: "web.fill field", WebContext: "document", WebSelector: contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: "#field"}}}},
	}, request)
	if len(actions) != 7 {
		t.Fatal("incomplete action domain", actions)
	}
	ids := map[string]bool{}
	for index, action := range actions {
		if ids[action.ID] {
			t.Fatal("native/web choice identifiers collided", action.ID)
		}
		ids[action.ID] = true
		if index < 4 {
			direction := []string{"up", "down", "left", "right"}[index]
			if action.Params["direction"] != direction || object(action.Params, "selector")["id"] != "list" || !strings.Contains(action.Description, "direction="+direction) {
				t.Fatal("direction was detached from its target", action)
			}
			continue
		}
		ref := getString(action.Params, "inputRef")
		input := request.Inputs[ref]
		if action.Params["text"] != input.Text || action.Params["replace"] != input.Replace || !strings.Contains(action.Description, ref) {
			t.Fatal("input reference lost its exact authored value", action)
		}
		if action.Operation == "web.fill" && (!input.Replace || action.Params["contextId"] != "document") {
			t.Fatal("web fill offered unsupported append or lost document binding", action)
		}
	}
	// Each complete command owns its parameters; changing one cannot silently
	// change a different direction or input option.
	actions[0].Params["direction"] = "changed"
	if actions[1].Params["direction"] != "down" {
		t.Fatal("distinct commands share mutable parameter maps")
	}
}

func TestGoalExcludesOnlyExecutedActionAtTheSameCompleteNativeState(t *testing.T) {
	yes := true
	observation := contracts.Observation{Projection: contracts.ObserveTree, TreeComplete: &yes, TreeStructure: "hierarchical", AppContext: "app",
		Viewport: map[string]any{"physicalSize": []int64{400, 800}},
		Tree:     []contracts.UINode{{NodeID: "capture-one", ID: "list", Text: "Bottom of list", Enabled: true, Visible: &yes, Bounds: []int64{0, 0, 400, 800}, Scrollable: &yes}}}
	request := contracts.GoalRequest{}
	actions := goalActions([]goalCandidate{{Operation: "scroll", Selector: map[string]any{"id": "list"}}}, request)
	progress := goalProgress{}
	first, feedback, err := progress.available(observation, contracts.WebInspection{}, request, actions, nil)
	if err != nil || len(first) != 4 || feedback != "" {
		t.Fatal(first, feedback, err)
	}
	if err := progress.advance(first[0].edge, first[0].Description); err != nil {
		t.Fatal(err)
	}
	observation.Tree[0].NodeID = "capture-two"
	next, feedback, err := progress.available(observation, contracts.WebInspection{}, request, actions, nil)
	if err != nil || len(next) != 3 || !strings.Contains(feedback, "UI is unchanged") {
		t.Fatal(next, feedback, err)
	}
	for _, action := range next {
		if action.Params["direction"] == "up" {
			t.Fatal("unchanged UI offered the completed upward swipe again", action)
		}
	}
	if err := progress.advance(next[0].edge, "Scroll in a different direction"); err != nil {
		t.Fatal(err)
	}
	observation.Tree[0].Text = "A different list page"
	next, feedback, err = progress.available(observation, contracts.WebInspection{}, request, actions, nil)
	if err != nil || len(next) != 4 || !strings.Contains(feedback, "UI changed") || observation.Tree[0].NodeID != "capture-two" {
		t.Fatal("real state changes or original capture identity were lost", next, feedback, err)
	}
	observation.TreeComplete = nil
	next, feedback, err = progress.available(observation, contracts.WebInspection{}, request, actions, nil)
	if err != nil || len(next) != 4 || feedback != "" {
		t.Fatal("partial UI was treated as proof of an unchanged state", next, feedback, err)
	}
}

func TestGoalWebProgressIgnoresCaptureReferencesButRetainsActualValues(t *testing.T) {
	request := contracts.GoalRequest{Web: contracts.GoalWebScope{URL: "https://example.test"}}
	view := contracts.WebInspection{Complete: true, Binding: contracts.WebBinding{ContextID: "first-document", URL: request.Web.URL},
		Elements: []contracts.WebElement{{NodeID: "first-node", ID: "button", Text: "Open", TextComplete: true, Visible: true, Enabled: true}}}
	actions := func() []goalCandidate {
		return goalActions(goalWebCandidates(view, request), request)
	}
	progress := goalProgress{}
	first, _, err := progress.available(contracts.Observation{}, view, request, actions(), nil)
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	if err := progress.advance(first[0].edge, first[0].Description); err != nil {
		t.Fatal(err)
	}
	view.CaptureID, view.Binding.ContextID, view.Elements[0].NodeID = "second-capture", "second-document", "second-node"
	next, _, err := progress.available(contracts.Observation{}, view, request, actions(), nil)
	if err != nil || len(next) != 0 {
		t.Fatal("capture-local references made the completed command appear new", next, err)
	}
	view.Elements[0].Text = "Opened"
	next, _, err = progress.available(contracts.Observation{}, view, request, actions(), nil)
	if err != nil || len(next) != 1 || view.Elements[0].NodeID != "second-node" {
		t.Fatal("actual web state was ignored or capture mutated", next, err)
	}
}
