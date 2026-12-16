package webview

import (
	"context"
	"errors"
	"github.com/vilox-io/vilox/engine/contracts"
)

type browserOpening struct {
	scope  Scope
	device string
	done   chan struct{}
}

// Pending setup belongs to the same exact scope as its eventual browser. Close
// first seals that scope, then waits for every existing caller (including
// callers queued behind another setup) before collecting producers. Neither
// setup nor close holds a global lock during platform I/O.
func (m *Manager) beginBrowserOpen(ctx context.Context, scope Scope, device contracts.Device) (func(), error) {
	key := browserKey(scope, device.DeviceID)
	call := &browserOpening{scope: scope, device: device.DeviceID, done: make(chan struct{})}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if m.scopeClosed(scope, device.DeviceID) {
		m.mu.Unlock()
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	m.openingCalls[call] = struct{}{}
	m.mu.Unlock()
	leave := func() {
		m.mu.Lock()
		if m.openings[key] == call {
			delete(m.openings, key)
		}
		delete(m.openingCalls, call)
		close(call.done)
		m.mu.Unlock()
	}
	for {
		m.mu.Lock()
		if err := ctx.Err(); err != nil {
			m.mu.Unlock()
			leave()
			return nil, err
		}
		if m.scopeClosed(scope, device.DeviceID) {
			m.mu.Unlock()
			leave()
			return nil, errors.New("WEBVIEW_OWNER_CLOSED")
		}
		prior := m.openings[key]
		if prior == nil {
			m.openings[key] = call
			m.mu.Unlock()
			return leave, nil
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			leave()
			return nil, ctx.Err()
		case <-prior.done:
		}
	}
}

func waitBrowserOpenings(ctx context.Context, pending []<-chan struct{}) error {
	for _, done := range pending {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	return ctx.Err()
}
