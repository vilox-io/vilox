package orchestrator

import (
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

// Capture identities do not prove progress. Only an observed unchanged result
// exhausts an edge; productive routes must remain available for backtracking.
type goalEdge struct{ state, action string }

type goalScene struct {
	App             string               `json:"app,omitempty"`
	URL             string               `json:"url,omitempty"`
	VisibleText     []string             `json:"visibleText"`
	KeyboardVisible *bool                `json:"keyboardVisible"`
	VisibleTree     []contracts.UINode   `json:"visibleTree,omitempty"`
	UnshownElements []goalUnshownElement `json:"unshownElements,omitempty"`
	Viewport        map[string]any       `json:"viewport,omitempty"`
}

type goalObservedAction struct {
	Action         string    `json:"action"`
	Before         goalScene `json:"before"`
	After          goalScene `json:"after"`
	SemanticChange string    `json:"semanticChange"`
}

type goalProgress struct {
	noProgress    map[goalEdge]struct{}
	last          goalEdge
	pendingAction string
	before        goalScene
	current       goalScene
	observed      []goalObservedAction
}

func semanticNodes(nodes []contracts.UINode) []contracts.UINode {
	result := make([]contracts.UINode, len(nodes))
	for index, node := range nodes {
		node.NodeID = ""
		node.Children = semanticNodes(node.Children)
		result[index] = node
	}
	return result
}

func nativeGoalState(observation contracts.Observation) (string, error) {
	// Partial or pixel-only captures cannot prove that semantic state stayed
	// unchanged. A canvas action may advance without changing its AX node.
	if !contracts.ObservationHasTree(observation.Projection) || observation.TreeComplete == nil || !*observation.TreeComplete {
		return "", nil
	}
	state, err := json.Marshal(map[string]any{"app": observation.AppContext, "viewport": observation.Viewport,
		"keyboardVisible": observation.KeyboardVisible, "tree": semanticNodes(observation.Tree)})
	return string(state), err
}

func nativeGoalAction(observation contracts.Observation, operation string, params map[string]any) (string, error) {
	if (operation == "tap" || operation == "swipe" || operation == "vision") && len(object(params, "selector")) == 0 {
		return "", nil
	}
	actual := make(map[string]any, len(params))
	for key, value := range params {
		actual[key] = value
	}
	if selector := object(params, "selector"); len(selector) > 0 {
		resolution, err := uiselect.Resolve(observation, selector)
		if err != nil || !resolution.Complete || len(resolution.Nodes) != 1 {
			return "", errors.New("MODEL_TARGET_UNAVAILABLE")
		}
		actual["selector"] = semanticNodes(resolution.Nodes)
	}
	action, err := json.Marshal(map[string]any{"operation": operation, "params": actual})
	return string(action), err
}

func webGoalState(view contracts.WebInspection) (string, error) {
	if !view.Complete {
		return "", nil
	}
	elements := append([]contracts.WebElement(nil), view.Elements...)
	for index := range elements {
		elements[index].NodeID = ""
	}
	state, err := json.Marshal(map[string]any{"url": view.Binding.URL, "rootPath": view.Binding.RootPath, "elements": elements})
	return string(state), err
}

func webGoalAction(operation string, params map[string]any) (string, error) {
	actual := make(map[string]any, len(params))
	for key, value := range params {
		if key != "contextId" {
			actual[key] = value
		}
	}
	action, err := json.Marshal(map[string]any{"operation": operation, "params": actual})
	return string(action), err
}

// Normalize the current observation once, not once per candidate. Unknown
// semantic state never authorizes removing actions as already exhausted.
func (p *goalProgress) available(observation contracts.Observation, view contracts.WebInspection, request contracts.GoalRequest, actions []goalCandidate, decisionState map[string]any) ([]goalCandidate, string, error) {
	state, err := nativeGoalState(observation)
	if request.Web.URL != "" {
		state, err = webGoalState(view)
	}
	if err != nil {
		return nil, "", err
	}
	texts, _ := decisionState["visibleText"].([]string)
	p.current = goalScene{App: observation.AppContext, VisibleText: append([]string{}, texts...), KeyboardVisible: observation.KeyboardVisible}
	p.current.VisibleTree, _ = decisionState["visibleTree"].([]contracts.UINode)
	p.current.UnshownElements, _ = decisionState["unshownElements"].([]goalUnshownElement)
	p.current.Viewport = observation.Viewport
	if request.Web.URL != "" {
		p.current.VisibleTree, p.current.Viewport = nil, nil
		p.current.UnshownElements = nil
		p.current.URL, p.current.VisibleText = view.Binding.URL, []string{}
		for _, element := range view.Elements {
			if element.Visible && element.Text != "" {
				p.current.VisibleText = append(p.current.VisibleText, element.Text)
			}
		}
	}
	feedback := ""
	if p.pendingAction != "" {
		change := "unavailable"
		if state != "" && p.last.state != "" {
			change = "changed"
			feedback = "The complete semantic UI changed after the previous action; this does not certify the goal."
			if state == p.last.state {
				change = "unchanged"
				feedback = "The complete semantic UI is unchanged after the previous action. Its SDK completion did not advance the observed UI. Choose a different applicable action."
				if p.noProgress == nil {
					p.noProgress = make(map[goalEdge]struct{})
				}
				p.noProgress[p.last] = struct{}{}
			}
		}
		p.observed = append(p.observed, goalObservedAction{Action: p.pendingAction, Before: p.before, After: p.current, SemanticChange: change})
		p.pendingAction = ""
	}
	result := []goalCandidate{}
	for _, candidate := range actions {
		if state != "" && candidate.Operation != "vision" && candidate.Operation != "finish" && candidate.Operation != "none" {
			var action string
			if request.Web.URL != "" {
				action, err = webGoalAction(candidate.Operation, candidate.Params)
			} else {
				action, err = nativeGoalAction(observation, candidate.Operation, candidate.Params)
			}
			if err != nil {
				return nil, "", err
			}
			if action != "" {
				candidate.edge = goalEdge{state: state, action: action}
				if _, exhausted := p.noProgress[candidate.edge]; exhausted {
					continue
				}
			}
		}
		result = append(result, candidate)
	}
	return result, feedback, nil
}

func (p *goalProgress) advance(edge goalEdge, description string) error {
	if _, repeated := p.noProgress[edge]; repeated {
		return errors.New("GOAL_NO_PROGRESS")
	}
	p.last, p.pendingAction, p.before = edge, description, p.current
	return nil
}
