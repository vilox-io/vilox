package netplane

import (
	"context"
	"errors"
	"net"
)

// Shutdown owns these host producers even if a device's original capture is
// unconfirmed. Drain them without closing its source/route or releasing its
// durable capture owner. Normal Session/attempt close retains its stricter order.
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
	id := l.session.SessionID
	l.retiring = true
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
			result = errors.Join(result, errors.New("NETWORK_LISTENER_STOP_UNCONFIRMED"))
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
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	return errors.Join(result, n.DB.Append(persist, l.workspaceID, "network.host_producers_stopped", id, map[string]any{"sessionId": id, "deviceId": l.deviceID, "localClosed": result == nil, "remoteCaptureSettled": false}))
}
