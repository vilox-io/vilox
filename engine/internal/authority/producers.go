package authority

import (
	"context"
	"errors"
)

type liveCall struct {
	Lifecycle bool
	Cancel    context.CancelFunc
	Done      chan struct{}
}

func (a *Authority) registerCall(device, id string, cancel context.CancelFunc) *liveCall {
	call := &liveCall{Cancel: cancel, Done: make(chan struct{})}
	a.mu.Lock()
	if a.live[device] == nil {
		a.live[device] = map[string]*liveCall{}
	}
	a.live[device][id] = call
	a.mu.Unlock()
	return call
}
func (a *Authority) finishCall(device, id string, call *liveCall) {
	a.mu.Lock()
	delete(a.live[device], id)
	close(call.Done)
	a.mu.Unlock()
}
func (a *Authority) closeLiveCalls(ctx context.Context, device string) error {
	a.mu.Lock()
	calls := []*liveCall{}
	for _, call := range a.live[device] {
		call.Cancel()
		calls = append(calls, call)
	}
	a.mu.Unlock()
	for _, call := range calls {
		select {
		case <-call.Done:
		case <-ctx.Done():
			return errors.New("STUDIO_INPUT_PRODUCER_STILL_ACTIVE")
		}
	}
	return nil
}

// The same live-call owner spans local materialization, remote preparation,
// checkpoint and dispatch. It is never detached into a recovery worker.
func (a *Authority) closeLifecycleCalls(ctx context.Context, device string) error {
	a.mu.Lock()
	calls := []*liveCall{}
	for _, call := range a.live[device] {
		if call.Lifecycle {
			call.Cancel()
			calls = append(calls, call)
		}
	}
	a.mu.Unlock()
	for _, call := range calls {
		select {
		case <-call.Done:
		case <-ctx.Done():
			return errors.New("NATIVE_LIFECYCLE_CALL_STILL_ACTIVE")
		}
	}
	return nil
}

// Called under the device lane immediately after a persisted Stop. Waiting
// remains outside that lane; no callback can acquire a fresh dispatch budget.
func (a *Authority) cancelLifecycleCalls(device string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, call := range a.live[device] {
		if call.Lifecycle {
			call.Cancel()
		}
	}
}
