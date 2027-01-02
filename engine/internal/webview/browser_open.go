package webview

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
)

type browserCalls struct {
	scope  Scope
	device string
	turn   chan struct{}
	done   chan struct{}
	count  int
}

// Opening, inspection and input share one cancellable turn per browser.
// Count queued callers too, so cleanup cannot release a scope while its
// previous generation can still enter. No manager lock spans platform I/O.
func (m *Manager) beginBrowserCall(ctx context.Context, scope Scope, device contracts.Device) (func(), error) {
	key := browserKey(scope, device.DeviceID)
	m.mu.Lock()
	if m.scopeClosed(scope, device.DeviceID) {
		m.mu.Unlock()
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	calls := m.calls[key]
	if calls == nil {
		calls = &browserCalls{scope: scope, device: device.DeviceID, turn: make(chan struct{}, 1), done: make(chan struct{})}
		m.calls[key] = calls
	}
	calls.count++
	m.mu.Unlock()
	finish := func() {
		m.mu.Lock()
		calls.count--
		if calls.count == 0 {
			delete(m.calls, key)
			close(calls.done)
		}
		m.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		finish()
		return nil, ctx.Err()
	case calls.turn <- struct{}{}:
	}
	leave := func() { <-calls.turn; finish() }
	m.mu.Lock()
	closed := m.scopeClosed(scope, device.DeviceID)
	m.mu.Unlock()
	if closed {
		leave()
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func waitBrowserCalls(ctx context.Context, pending []<-chan struct{}) error {
	for _, done := range pending {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	return ctx.Err()
}
