package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/base64"
	"errors"
	"fmt"

	"dev.vilox/engine/internal/authority"
	uiselect "dev.vilox/engine/internal/selector"
)

// Captured facts outside the visible projection can guide exploration, but
// never enter the finite action domain. Ancestor IDs describe source hierarchy,
// not a selector or a claim about which scroll direction reaches the element.
type goalUnshownElement struct {
	Node        contracts.UINode `json:"node"`
	AncestorIDs []string         `json:"ancestorIds"`
}

func goalDecisionState(observation contracts.Observation, history publicActionHistory) (map[string]any, error) {
	// The runner owns completion checks. Future selectors are not current-page
	// action targets and can contradict the next-step judgment (e.g. the return
	// button exists only after opening the requested page).
	state := map[string]any{"app": observation.AppContext, "recentPublicResults": history.Context()}
	if !contracts.ObservationHasTree(observation.Projection) {
		return state, nil
	}
	layout, err := uiselect.Layout(observation)
	if err != nil {
		return nil, err
	}
	// Read-only text supplies page context that the finite action list cannot:
	// headings, status, and other non-clickable content. It grants no targets.
	texts, seen := []string{}, map[string]bool{}
	unshown := []goalUnshownElement{}
	var visit func([]contracts.UINode, []int64, []string) []contracts.UINode
	visit = func(nodes []contracts.UINode, parentBounds []int64, ancestorIDs []string) []contracts.UINode {
		visible := []contracts.UINode{}
		for _, node := range nodes {
			bounds := uiselect.Intersect(parentBounds, node.Bounds)
			shown := authority.Visible(node) && uiselect.ValidBounds(bounds)
			if shown {
				values := []string{node.Text}
				if node.Label != nil {
					values = append(values, *node.Label)
				}
				for _, value := range values {
					if value != "" && !seen[value] {
						texts, seen[value] = append(texts, value), true
					}
				}
			}
			childAncestors := ancestorIDs
			if node.ID != "" {
				childAncestors = append(append([]string(nil), ancestorIDs...), node.ID)
			}
			children := visit(node.Children, bounds, childAncestors)
			if shown {
				// Keep actual hierarchy, clipped positions and exposed states.
				// Capture-local handles are not model action addresses.
				node.NodeID, node.Bounds, node.Children = "", bounds, children
				visible = append(visible, node)
			} else {
				// Preserve only named/textual source facts. Anonymous structural
				// wrappers remain represented by their descendants and ancestors.
				if node.ID != "" || node.Text != "" || node.Label != nil && *node.Label != "" {
					node.NodeID, node.Children = "", nil
					unshown = append(unshown, goalUnshownElement{Node: node, AncestorIDs: append([]string(nil), ancestorIDs...)})
				}
				visible = append(visible, children...)
			}
		}
		return visible
	}
	state["visibleTree"] = visit(observation.Tree, layout.Viewport, nil)
	state["unshownElements"] = unshown
	state["viewport"], state["treeStructure"], state["treeComplete"] = observation.Viewport, observation.TreeStructure, observation.TreeComplete
	state["visibleText"], state["keyboardVisible"] = texts, observation.KeyboardVisible
	return state, nil
}

func (o *Orchestrator) goalDecisions(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation, request contracts.GoalRequest, state map[string]any, questions []model.Question) ([]model.Answer, error) {
	if request.DecisionSource == "host" {
		return o.waitHostDecision(ctx, workspace, a, observation, request, questions)
	}
	config, session, err := o.agentModelCapability(ctx, workspace, a.AttemptID, model.DecideCapability)
	if err != nil {
		return nil, err
	}
	images := []model.DecisionImage{}
	if observation.ScreenshotRef != "" {
		data, _, release, err := o.Evidence.ReadOwned(ctx, observation.ScreenshotRef, workspace)
		if err != nil {
			return nil, err
		}
		defer release()
		images = append(images, model.DecisionImage{Reference: observation.ScreenshotRef, PNGBase64: base64.StdEncoding.EncodeToString(data)})
	}
	response, err := o.Model.Decide(ctx, workspace, a.AttemptID, config, session, model.DecisionRequest{ObservationID: observation.ObsID,
		State: state, Images: images, Questions: questions})
	if err != nil {
		return nil, err
	}
	for _, answer := range response.Answers {
		if answer.Type != "choice" {
			return nil, errors.New("GOAL_DECISION_REFUSED")
		}
	}
	return response.Answers, nil
}

func (o *Orchestrator) goalChoice(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation, request contracts.GoalRequest, state map[string]any, question model.Question) (string, error) {
	choices := question.Choices
	if len(choices) == 0 {
		return "", errors.New("GOAL_NO_APPLICABLE_ACTION")
	}
	if len(choices) == 1 {
		return choices[0].Value, nil
	}
	if len(choices) <= 255 {
		answers, err := o.goalDecisions(ctx, workspace, a, observation, request, state, []model.Question{question})
		if err != nil {
			return "", err
		}
		return answers[0].Choice, nil
	}
	// Every original description is supplied. Batch page-local choices, retaining
	// an explicit absence option, then choose among their actual shortlists.
	// This avoids both blind first/last summaries and sequential page requests.
	byID := make(map[string]model.Choice, len(choices))
	for _, choice := range choices {
		byID[choice.Value] = choice
	}
	absent := "_none"
	for byID[absent].Value != "" {
		absent += "_"
	}
	shortlist := []model.Choice{}
	for start := 0; start < len(choices); {
		questions := []model.Question{}
		for len(questions) < 400 && start < len(choices) {
			end := start + 254
			if end > len(choices) {
				end = len(choices)
			}
			page := append([]model.Choice{}, choices[start:end]...)
			page = append(page, model.Choice{Value: absent, Description: "No applicable candidate on this page"})
			questions = append(questions, model.Question{Name: fmt.Sprintf("%s_page_%d", question.Name, start/254), Type: "choice", Instructions: question.Instructions + " Choose only from this page; select its absence option when no candidate here fits. Other pages are separate questions.", Choices: page})
			start = end
		}
		answers, err := o.goalDecisions(ctx, workspace, a, observation, request, state, questions)
		if err != nil {
			return "", err
		}
		for _, answer := range answers {
			if answer.Choice != absent {
				candidate, exists := byID[answer.Choice]
				if !exists {
					return "", errors.New("GOAL_CANDIDATE_INVALID")
				}
				shortlist = append(shortlist, candidate)
			}
		}
	}
	question.Choices = shortlist
	return o.goalChoice(ctx, workspace, a, observation, request, state, question)
}
