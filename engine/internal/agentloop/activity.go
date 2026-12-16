package agentloop

import (
	"context"
	"errors"
	"sync"
)

type Activities struct {
	mu     sync.Mutex
	active map[activityKey]*activity
}

type activityKey struct {
	workspace string
	id        string
}

type activity struct {
	cancel    context.CancelFunc
	done      chan struct{}
	inputs    []turnInput
	cancelled bool
}

func (a *Activities) Begin(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	key := activityKey{workspace: workspace, id: id}
	sessionCtx, cancel := context.WithCancel(ctx)
	current := &activity{cancel: cancel, done: make(chan struct{})}

	a.mu.Lock()
	if _, exists := a.active[key]; exists {
		a.mu.Unlock()
		cancel()
		return nil, nil, errors.New("AGENT_SESSION_ACTIVE")
	}
	if a.active == nil {
		a.active = make(map[activityKey]*activity)
	}
	a.active[key] = current
	a.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			a.mu.Lock()
			if a.active[key] == current {
				delete(a.active, key)
			}
			close(current.done)
			a.mu.Unlock()
		})
	}
	return sessionCtx, release, nil
}

func (a *Activities) Cancel(ctx context.Context, workspace, id string) error {
	a.mu.Lock()
	current := a.active[activityKey{workspace, id}]
	if current == nil {
		a.mu.Unlock()
		return nil
	}
	current.cancelled = true
	current.cancel()
	a.mu.Unlock()
	// The active writer must release its lease before cancellation saves
	// the terminal state, so an immediate follow-up can own the next turn.
	select {
	case <-current.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type turnInput struct {
	text  string
	saved chan error
}

// Queue an instruction on the existing writer. Acknowledge it only after
// that writer has persisted it, or start a new turn if the writer finished.
func (a *Activities) steer(ctx context.Context, workspace, id, text string) (bool, error) {
	a.mu.Lock()
	current := a.active[activityKey{workspace, id}]
	if current == nil {
		a.mu.Unlock()
		return false, nil
	}
	input := turnInput{text: text, saved: make(chan error, 1)}
	current.inputs = append(current.inputs, input)
	a.mu.Unlock()
	select {
	case err := <-input.saved:
		return true, err
	case <-current.done:
		select {
		case err := <-input.saved:
			return true, err
		default:
			if current.cancelled {
				return true, context.Canceled
			}
			return false, nil
		}
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

func (s *Service) acceptInputs(ctx context.Context, session *Session) (bool, error) {
	a := s.Activities
	a.mu.Lock()
	current := a.active[activityKey{session.WorkspaceID, session.ID}]
	var inputs []turnInput
	if current != nil {
		inputs = current.inputs
		current.inputs = nil
	}
	a.mu.Unlock()
	if len(inputs) == 0 {
		return false, nil
	}
	for _, input := range inputs {
		s.appendMessage(session, MessageUser, input.text, nil)
	}
	session.Status = StatusPlanning
	session.Step = 0
	err := s.put(ctx, session, "agent.session.message", nil)
	for _, input := range inputs {
		input.saved <- err
	}
	return true, err
}
