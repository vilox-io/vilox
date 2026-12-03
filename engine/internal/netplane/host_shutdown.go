package netplane

import (
	"context"
	"errors"
	"net"
)

// Shutdown drains host producers without closing the source or route.
func (n *Netplane) stopSessionHost(ctx context.Context, id string) error {
	n.mu.Lock()
	l := n.listeners[id]
	if l == nil {
		n.mu.Unlock()
		return nil
	}
	n.mu.Unlock()
	return n.stopCapturedSessionHost(ctx, l)
}

// The caller captures the original listener under mu. Closing its producers
// must not select a replacement listener by session ID after that check.
func (n *Netplane) stopCapturedSessionHost(ctx context.Context, l *listener) error {
	n.mu.Lock()
	endpoints := []*attemptEndpoint{}
	connections := []*boundConn{}
	for _, e := range l.endpoints {
		endpoints = append(endpoints, e)
		if e.current != nil {
			found := false
			for _, b := range l.pending {
				found = found || b == e.current
			}
			if !found {
				l.pending = append(l.pending, e.current)
			}
			e.current = nil
		}
	}
	for connection := range l.conns {
		connections = append(connections, connection)
	}
	n.mu.Unlock()
	var result error
	closeListener := func(listener net.Listener, closeServer func() error, done <-chan struct{}) {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			result = errors.Join(result, err)
		}
		if err := closeServer(); err != nil && !errors.Is(err, net.ErrClosed) {
			result = errors.Join(result, err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			result = errors.Join(result, ctx.Err())
		}
	}
	closeListener(l.net, l.server.Close, l.serveDone)
	for _, e := range endpoints {
		closeListener(e.net, e.server.Close, e.done)
		n.mu.Lock()
		e.closing = false
		n.mu.Unlock()
	}
	for _, connection := range connections {
		connection.closeOwnedResource()
	}
	_, err := n.closeBindings(ctx, l, "")
	result = errors.Join(result, err)
	return result
}
