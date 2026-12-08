package webview

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"errors"
)

type browserOpening struct {
	scope  Scope
	device string
	done   chan struct{}
}

// Pending setup belongs to the same exact scope as its eventual browser. Close
// first seals that scope, then waits for its existing setups before collecting
// producers. Neither setup nor close holds a global lock during platform I/O.
func (m *Manager) beginBrowserOpen(ctx context.Context, scope Scope, device contracts.Device) (func(), error) {
	key := browserKey(scope, device.DeviceID)
	for {
		m.mu.Lock()
		if err := ctx.Err(); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		if m.scopeClosed(scope, device.DeviceID) {
			m.mu.Unlock()
			return nil, errors.New("WEBVIEW_OWNER_CLOSED")
		}
		prior := m.openings[key]
		if prior == nil {
			opening := &browserOpening{scope: scope, device: device.DeviceID, done: make(chan struct{})}
			m.openings[key] = opening
			m.known[key] = struct {
				scope  Scope
				device contracts.Device
			}{scope, device}
			m.mu.Unlock()
			return func() {
				m.mu.Lock()
				delete(m.openings, key)
				close(opening.done)
				m.mu.Unlock()
			}, nil
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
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
