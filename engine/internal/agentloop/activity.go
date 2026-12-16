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
	cancel context.CancelFunc
}

func (a *Activities) Begin(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	key := activityKey{workspace: workspace, id: id}
	sessionCtx, cancel := context.WithCancel(ctx)
	current := &activity{cancel: cancel}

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
			a.mu.Unlock()
		})
	}
	return sessionCtx, release, nil
}

func (a *Activities) Cancel(workspace, id string) {
	key := activityKey{workspace: workspace, id: id}
	a.mu.Lock()
	current := a.active[key]
	a.mu.Unlock()
	if current != nil {
		current.cancel()
	}
}
