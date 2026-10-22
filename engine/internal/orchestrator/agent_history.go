package orchestrator

import "context"

// Model actions within one attempt share an ordered public history. The gate
// covers observation, inference and dispatch, so concurrent author calls cannot
// select from a page changed by another model action in the same attempt.
type agentActionContext struct {
	gate    chan struct{}
	history publicActionHistory
}

func (o *Orchestrator) enterAgentAction(ctx context.Context, attempt string) (*agentActionContext, func(), error) {
	value, _ := o.agentActions.LoadOrStore(attempt, &agentActionContext{gate: make(chan struct{}, 1)})
	action := value.(*agentActionContext)
	select {
	case action.gate <- struct{}{}:
		return action, func() { <-action.gate }, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}
