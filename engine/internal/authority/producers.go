package authority

import (
	"context"
	"errors"
	"time"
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

// Expiration is advisory; a concurrent renewal or unresolved input wins over expiry.
func (a *Authority) ReleaseExpired(ctx context.Context, workspace, hold string, now time.Time) error {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	lock := a.lane(h.DeviceID)
	lock.Lock()
	h, e = a.Hold(ctx, hold, workspace)
	if e != nil {
		lock.Unlock()
		return e
	}
	expiry, e := time.Parse(time.RFC3339Nano, h.ExpiresAt)
	if e != nil {
		lock.Unlock()
		return e
	}
	if h.State != "offline_hold" || expiry.After(now) {
		lock.Unlock()
		return nil
	}
	h.State = "expiring"
	e = a.Store.Put(ctx, "hold", hold, workspace, h)
	lock.Unlock()
	if e != nil {
		return e
	}
	return a.Release(ctx, workspace, hold)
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
