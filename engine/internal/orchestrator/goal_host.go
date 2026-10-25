package orchestrator

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
)

// A host answers the same finite questions as a configured decider. The live
// GoalRunner still owns sequencing, cancellation and native dispatch. This
// rendezvous never resumes a goal or replays an input after an Engine restart.
type hostGoalDecision struct {
	mu                  sync.Mutex
	workspace, runID    string
	pending             contracts.GoalDecision
	published, answered bool
	ctx                 context.Context
	answer              chan []model.Answer
}

func (o *Orchestrator) waitHostDecision(ctx context.Context, workspace string, a contracts.Attempt, observation contracts.Observation, request contracts.GoalRequest, questions []model.Question) ([]model.Answer, error) {
	decision := contracts.GoalDecision{DecisionID: store.ID("decision"), ObservationID: observation.ObsID, App: observation.AppContext,
		Questions: []contracts.GoalQuestion{}, EvidenceRefs: nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)}
	for _, question := range questions {
		if question.Type != "choice" {
			return nil, errors.New("GOAL_HOST_QUESTION_UNSUPPORTED")
		}
		q := contracts.GoalQuestion{Name: question.Name, Instructions: question.Instructions, Choices: []contracts.GoalChoice{}}
		for _, choice := range question.Choices {
			q.Choices = append(q.Choices, contracts.GoalChoice{Value: choice.Value, Description: choice.Description})
		}
		decision.Questions = append(decision.Questions, q)
	}
	if err := contracts.Validate("GoalDecision", decision); err != nil {
		return nil, err
	}
	pending := &hostGoalDecision{workspace: workspace, runID: a.RunID,
		pending: decision, ctx: ctx, answer: make(chan []model.Answer, 1)}
	key := a.AttemptID + ":" + request.OperationID
	pending.mu.Lock()
	if _, exists := o.hostDecisions.LoadOrStore(key, pending); exists {
		pending.mu.Unlock()
		return nil, errors.New("GOAL_DECISION_ALREADY_PENDING")
	}
	defer o.hostDecisions.CompareAndDelete(key, pending)
	err := o.Store.Batch(ctx, []store.Doc{{Kind: "goal_decision", ID: decision.DecisionID, Workspace: workspace, CreateOnly: true,
		Value: map[string]any{"runId": a.RunID, "attemptId": a.AttemptID, "operationId": request.OperationID, "question": decision}}},
		"goal.awaiting_decision", a.AttemptID, map[string]any{"runId": a.RunID, "operationId": request.OperationID, "decisionId": decision.DecisionID})
	pending.published = err == nil
	pending.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answers := <-pending.answer:
		return answers, nil
	}
}

func (o *Orchestrator) pendingGoalDecision(attemptID, operationID string) *contracts.GoalDecision {
	raw, exists := o.hostDecisions.Load(attemptID + ":" + operationID)
	if !exists {
		return nil
	}
	pending := raw.(*hostGoalDecision)
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if !pending.published || pending.answered || pending.ctx.Err() != nil {
		return nil
	}
	// Callers cannot mutate the live candidate set while another host
	// submits its selection.
	copy := pending.pending
	copy.Questions = append([]contracts.GoalQuestion(nil), copy.Questions...)
	for index := range copy.Questions {
		copy.Questions[index].Choices = append([]contracts.GoalChoice(nil), copy.Questions[index].Choices...)
	}
	copy.EvidenceRefs = append([]string(nil), copy.EvidenceRefs...)
	return &copy
}

func (o *Orchestrator) DecideGoal(ctx context.Context, workspace, attemptID, operationID, decisionID string, answers []contracts.GoalAnswer) error {
	raw, exists := o.hostDecisions.Load(attemptID + ":" + operationID)
	if !exists {
		return errors.New("GOAL_DECISION_NOT_PENDING")
	}
	pending := raw.(*hostGoalDecision)
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.workspace != workspace || pending.pending.DecisionID != decisionID {
		return errors.New("GOAL_DECISION_MISMATCH")
	}
	if !pending.published || pending.ctx.Err() != nil {
		return errors.New("GOAL_DECISION_NOT_PENDING")
	}
	if pending.answered {
		return errors.New("GOAL_DECISION_ALREADY_ANSWERED")
	}
	if len(answers) != len(pending.pending.Questions) {
		return errors.New("GOAL_ANSWERS_INVALID")
	}
	byName := make(map[string]string, len(answers))
	for _, answer := range answers {
		if _, duplicate := byName[answer.Name]; duplicate {
			return errors.New("GOAL_ANSWERS_INVALID")
		}
		byName[answer.Name] = answer.Choice
	}
	selected := make([]model.Answer, 0, len(answers))
	for _, question := range pending.pending.Questions {
		choice, exists := byName[question.Name]
		found := false
		for _, candidate := range question.Choices {
			found = found || exists && candidate.Value == choice
		}
		if !found {
			return errors.New("GOAL_ANSWERS_INVALID")
		}
		selected = append(selected, model.Answer{Name: question.Name, Type: "choice", Choice: choice})
	}
	// Publish the exact host answer before the runner can act on it. There
	// are no fabricated model probabilities or extra execution path.
	revision := int64(1)
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "goal_decision", ID: decisionID, Workspace: workspace, Expected: &revision,
		Value: map[string]any{"runId": pending.runID, "attemptId": attemptID, "operationId": operationID, "question": pending.pending, "answers": answers}}},
		"goal.decision_received", attemptID, map[string]any{"runId": pending.runID, "operationId": operationID, "decisionId": decisionID}); err != nil {
		return err
	}
	pending.answered = true
	pending.answer <- selected
	return nil
}
