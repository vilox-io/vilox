package netplane

import (
	"context"
	"errors"
	"net"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// CloseAttempt closes one exact attempt endpoint. Every local owner is closed
// even when an earlier step fails.
func (n *Netplane) CloseAttempt(ctx context.Context, workspace, sessionID, device, run, attempt string) error {
	n.mu.Lock()
	l := n.listeners[sessionID]
	if l == nil {
		n.mu.Unlock()
		return nil
	}
	if l.session.WorkspaceID != workspace {
		n.mu.Unlock()
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	e := l.endpoints[attempt]
	if e == nil {
		n.mu.Unlock()
		return nil
	}
	if e.closing {
		n.mu.Unlock()
		return errors.New("NETWORK_ENDPOINT_CLOSING")
	}
	identity := e.info
	e.closing = true
	for _, binding := range append([]*runtimeBinding{e.current, l.current}, l.pending...) {
		if binding != nil && binding.Info.EndpointID == identity.EndpointID {
			binding.fenceAdmission()
		}
	}
	n.mu.Unlock()

	var cleanupErr error
	cleanupErr = errors.Join(cleanupErr, n.closeAttemptRouteAndCapture(ctx, workspace, identity))
	if err := e.net.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if err := e.server.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	select {
	case <-e.done:
	case <-ctx.Done():
		cleanupErr = errors.Join(cleanupErr, ctx.Err())
	}
	_, bindingErr := n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool {
		return b != nil && b.Info.EndpointID == identity.EndpointID
	})
	cleanupErr = errors.Join(cleanupErr, bindingErr)

	n.mu.Lock()
	if e.closing {
		e.closing = false
	}
	if cleanupErr == nil && l.endpoints[attempt] == e {
		delete(l.endpoints, attempt)
	}
	n.mu.Unlock()
	return cleanupErr
}

func (n *Netplane) closeAttemptRouteAndCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) error {
	var result error
	if _, err := n.closeAttemptCapture(ctx, workspace, endpoint); err != nil {
		result = errors.Join(result, err)
	}
	if endpoint.RouteID == "" {
		return result
	}
	if n.Routes == nil {
		return errors.Join(result, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE"))
	}
	routeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, err := n.Routes.Close(routeCtx, workspace, endpoint.RouteID)
	cancel()
	return errors.Join(result, err)
}

// CloseRun retires all bindings and endpoints owned by one run while leaving
// the Session's manual listener available for its normal restore transition.
func (n *Netplane) CloseRun(ctx context.Context, workspace, sessionID, device, owner string) (contracts.Binding, error) {
	n.mu.Lock()
	listener := n.listeners[sessionID]
	if listener != nil && listener.session.WorkspaceID != workspace {
		n.mu.Unlock()
		return contracts.Binding{}, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if listener == nil {
		n.mu.Unlock()
		return contracts.Binding{}, nil
	}
	endpoints := []contracts.NetworkAttemptEndpoint{}
	for _, endpoint := range listener.endpoints {
		if endpoint.info.RunID == owner {
			endpoints = append(endpoints, endpoint.info)
		}
	}
	n.mu.Unlock()

	var result error
	for _, endpoint := range endpoints {
		result = errors.Join(result, n.CloseAttempt(ctx, workspace, sessionID, device, owner, endpoint.AttemptID))
	}
	binding, err := n.closeBindings(ctx, listener, owner)
	result = errors.Join(result, err)
	return binding, result
}
