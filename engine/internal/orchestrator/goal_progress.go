package orchestrator

import (
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

// Progress is a semantic state/action edge, not a call or elapsed-time quota.
// A new capture number does not justify repeating an already executed action
// against the same state. Actual UI changes permit further goal progress.
type goalProgress struct{ visited map[string]struct{} }

func semanticNodes(nodes []contracts.UINode) []contracts.UINode {
	result := make([]contracts.UINode, len(nodes))
	for index, node := range nodes {
		node.NodeID = ""
		node.Children = semanticNodes(node.Children)
		result[index] = node
	}
	return result
}

func (p *goalProgress) advance(observation contracts.Observation, operation string, params map[string]any) error {
	// Partial or pixel-only captures cannot prove that semantic state stayed
	// unchanged. A canvas action may advance without changing its AX node.
	if !contracts.ObservationHasTree(observation.Projection) || observation.TreeComplete == nil || !*observation.TreeComplete ||
		(operation == "tap" || operation == "swipe" || operation == "vision") && len(object(params, "selector")) == 0 {
		return nil
	}
	actual := make(map[string]any, len(params))
	for key, value := range params {
		actual[key] = value
	}
	if selector := object(params, "selector"); len(selector) > 0 {
		resolution, err := uiselect.Resolve(observation, selector)
		if err != nil || !resolution.Complete || len(resolution.Nodes) != 1 {
			return errors.New("MODEL_TARGET_UNAVAILABLE")
		}
		actual["selector"] = semanticNodes(resolution.Nodes)
	}
	state, err := json.Marshal(map[string]any{
		"app": observation.AppContext, "viewport": observation.Viewport,
		"keyboardVisible": observation.KeyboardVisible, "tree": semanticNodes(observation.Tree),
		"operation": operation, "params": actual,
	})
	if err != nil {
		return err
	}
	key := string(state)
	if _, repeated := p.visited[key]; repeated {
		return errors.New("GOAL_NO_PROGRESS")
	}
	if p.visited == nil {
		p.visited = make(map[string]struct{})
	}
	p.visited[key] = struct{}{}
	return nil
}
