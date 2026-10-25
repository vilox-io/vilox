package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/base64"
	"errors"
	"fmt"
)

func (o *Orchestrator) goalDecisions(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation, request contracts.GoalRequest, history publicActionHistory, questions []model.Question) ([]model.Answer, error) {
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
		State: map[string]any{"goal": history.Goal(request.Goal), "app": observation.AppContext, "completionConditions": request.Until}, Images: images, Questions: questions})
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

func (o *Orchestrator) goalChoice(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation, request contracts.GoalRequest, history publicActionHistory, name string, choices []model.Choice) (string, error) {
	if len(choices) == 0 {
		return "", errors.New("GOAL_NO_APPLICABLE_ACTION")
	}
	if len(choices) == 1 {
		return choices[0].Value, nil
	}
	if len(choices) <= 255 {
		answers, err := o.goalDecisions(ctx, workspace, a, observation, request, history, []model.Question{{Name: name, Type: "choice", Instructions: "Choose the next applicable option for this goal using only current candidates and completed history. Select none when unsupported. Finish never certifies business success.", Choices: choices}})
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
			questions = append(questions, model.Question{Name: fmt.Sprintf("%s_page_%d", name, start/254), Type: "choice", Instructions: "Choose the most applicable candidate on this page to advance the goal, or the explicit absence option. Other pages are separate questions. A finish option cannot certify tests passed.", Choices: page})
			start = end
		}
		answers, err := o.goalDecisions(ctx, workspace, a, observation, request, history, questions)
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
	return o.goalChoice(ctx, workspace, a, observation, request, history, name, shortlist)
}
