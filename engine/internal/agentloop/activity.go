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

var errSessionActive = errors.New("AGENT_SESSION_ACTIVE")

type activityKey struct {
	workspace string
	id        string
}

type activity struct {
	cancel      context.CancelCauseFunc
	done        chan struct{}
	inputs      []*turnInput
	cancelled   bool
	detached    bool
	cancelOwner bool
	finished    bool
	started     bool // this lease has committed at least one session write
	onDisable   func() error
	closeErr    error
}

func (a *Activities) Begin(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	key := activityKey{workspace: workspace, id: id}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active[key] != nil {
		return nil, nil, errSessionActive
	}
	sessionCtx, finish := a.startLocked(ctx, key, false)
	return sessionCtx, finish, nil
}

func (a *Activities) startLocked(ctx context.Context, key activityKey, cancelOwner bool) (context.Context, func()) {
	sessionCtx, cancel := context.WithCancelCause(ctx)
	current := &activity{cancel: cancel, done: make(chan struct{}), cancelOwner: cancelOwner}
	if a.active == nil {
		a.active = make(map[activityKey]*activity)
	}
	a.active[key] = current
	return sessionCtx, a.release(key, current)
}

func (a *Activities) release(key activityKey, current *activity) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			if current.onDisable != nil {
				// Keep the lease until any in-flight receipt and the terminal
				// cancellation have both been persisted, including on metadata edits.
				a.mu.Unlock()
				current.closeErr = current.onDisable()
				a.mu.Lock()
			}
			current.cancel(nil)
			current.finished = true
			if a.active[key] == current && !current.detached {
				delete(a.active, key)
			}
			close(current.done)
			a.mu.Unlock()
		})
	}
}

func (a *Activities) markStarted(workspace, id string) {
	a.mu.Lock()
	if current := a.active[activityKey{workspace, id}]; current != nil {
		current.started = true
	}
	a.mu.Unlock()
}

func (a *Activities) started(workspace, id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.active[activityKey{workspace, id}]
	return current != nil && current.started
}

// Cancel cancels any active writer and returns the lease that owns the
// terminal cancellation write. The handoff keeps the key reserved across the
// writer's release, so a follow-up message cannot claim the session between
// the writer stopping and cancellation being persisted. Once accepted, the
// cancellation is no longer tied to the caller's request context.
func (a *Activities) Cancel(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	key := activityKey{workspace: workspace, id: id}
	base := context.WithoutCancel(ctx)
	for {
		a.mu.Lock()
		current := a.active[key]
		if current == nil || current.finished {
			sessionCtx, finish := a.startLocked(base, key, true)
			a.mu.Unlock()
			return sessionCtx, finish, nil
		}
		if !current.cancelOwner {
			current.cancelled = true
			current.detached = true
			current.cancel(nil)
		}
		done := current.done
		a.mu.Unlock()
		<-done
	}
}

// Reserve parked sessions and signal all live writers in one critical section.
// A writer keeps the key through settlement. A concurrent explicit Cancel
// waits for the same release and observes the terminal record.
func (a *Activities) stopWorkspace(ctx context.Context, workspace string, saved []string, settle func(string) error) ([]func(), []*activity) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var parked []func()
	var pending []*activity
	for key, current := range a.active {
		if key.workspace != workspace {
			continue
		}
		if !current.cancelOwner && !current.finished && current.onDisable == nil {
			current.cancelled = true
			current.onDisable = func() error { return settle(key.id) }
			current.cancel(ErrAgentDisabled)
		}
		pending = append(pending, current)
	}
	for _, id := range saved {
		key := activityKey{workspace, id}
		if a.active[key] != nil {
			continue
		}
		_, release := a.startLocked(ctx, key, true)
		current := a.active[key]
		current.onDisable = func() error { return settle(id) }
		parked = append(parked, release)
		pending = append(pending, current)
	}
	return parked, pending
}

type turnInput struct {
	text  string
	saved chan error
}

// Queue an instruction on the existing writer. Foreground callers wait until
// the writer persists it or start a new turn if the writer finished.
// Background callers confirm enqueue acceptance through queued and continue
// waiting here so an accepted input is never lost if the active turn ends first.
func (a *Activities) steer(ctx context.Context, workspace, id, text string, queued func()) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	a.mu.Lock()
	current := a.active[activityKey{workspace, id}]
	if current == nil {
		a.mu.Unlock()
		return false, nil
	}
	if current.cancelled || current.cancelOwner {
		a.mu.Unlock()
		return true, context.Canceled
	}
	input := &turnInput{text: text, saved: make(chan error, 1)}
	current.inputs = append(current.inputs, input)
	a.mu.Unlock()
	if queued != nil {
		select {
		case err := <-input.saved:
			return true, err
		default:
			queued()
		}
	}
	select {
	case err := <-input.saved:
		return true, err
	case <-current.done:
		select {
		case err := <-input.saved:
			return true, err
		default:
		}
		a.mu.Lock()
		removed := removeInput(current, input)
		cancelled := current.cancelled
		a.mu.Unlock()
		if !removed {
			return true, <-input.saved
		}
		if cancelled {
			return true, context.Canceled
		}
		return false, nil
	case <-ctx.Done():
		a.mu.Lock()
		removed := removeInput(current, input)
		a.mu.Unlock()
		if removed {
			return true, ctx.Err()
		}
		// The writer claimed the input before cancellation. Its durable
		// outcome, not the transport cancellation, is the acknowledgement.
		return true, <-input.saved
	}
}

func removeInput(current *activity, target *turnInput) bool {
	for index, input := range current.inputs {
		if input == target {
			copy(current.inputs[index:], current.inputs[index+1:])
			current.inputs[len(current.inputs)-1] = nil
			current.inputs = current.inputs[:len(current.inputs)-1]
			return true
		}
	}
	return false
}

func (s *Service) acceptInputs(ctx context.Context, session *Session) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	a := s.Activities
	a.mu.Lock()
	current := a.active[activityKey{session.WorkspaceID, session.ID}]
	var inputs []*turnInput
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
