package orchestrator

import (
	"context"
	"errors"
	"sync"
	"time"
)

const attemptOperationDrainTimeout = 6 * time.Minute // exceeds every admitted native and backend operation budget

type attemptOperations struct {
	mu       sync.Mutex
	closing  bool
	active   int
	deadline time.Time
	done     chan struct{}
}

// The author and its Engine operations share the same frozen case deadline.
// Unbounded Engine-owned work has no author deadline; shorter RPC/operation
// deadlines still win through the parent context.
func (o *Orchestrator) boundAttemptExecution(id string, ctx context.Context) {
	ops := o.operations(id)
	deadline, _ := ctx.Deadline()
	ops.mu.Lock()
	ops.deadline = deadline
	ops.mu.Unlock()
}

func (o *Orchestrator) attemptOperationContext(ctx context.Context, id string) (context.Context, context.CancelFunc) {
	ops := o.operations(id)
	ops.mu.Lock()
	deadline := ops.deadline
	ops.mu.Unlock()
	if deadline.IsZero() {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, deadline)
}

func (o *Orchestrator) operations(id string) *attemptOperations {
	value, _ := o.attemptOps.LoadOrStore(id, &attemptOperations{done: make(chan struct{})})
	return value.(*attemptOperations)
}

func (o *Orchestrator) enterAttemptOp(id string) (func(), error) {
	if err := o.Store.DispatchError(); err != nil {
		return nil, err
	}
	ops := o.operations(id)
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if ops.closing {
		return nil, errors.New("ATTEMPT_CLOSING")
	}
	ops.active++
	return func() {
		ops.mu.Lock()
		defer ops.mu.Unlock()
		ops.active--
		if ops.closing && ops.active == 0 {
			close(ops.done)
		}
	}, nil
}

func (o *Orchestrator) closeAttemptOps(id string) error {
	ops := o.operations(id)
	ops.mu.Lock()
	if !ops.closing {
		ops.closing = true
		if ops.active == 0 {
			close(ops.done)
		}
	}
	ops.mu.Unlock()
	timer := time.NewTimer(attemptOperationDrainTimeout)
	defer timer.Stop()
	select {
	case <-ops.done:
		return nil
	case <-timer.C:
		return errors.New("ATTEMPT_OPERATIONS_UNRESOLVED")
	}
}
