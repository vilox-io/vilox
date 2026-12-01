package netplane

import (
	"context"
	"errors"
	"net"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// CloseAttempt retires one exact attempt endpoint. Every local owner is closed
// even when an earlier step fails, and the endpoint is recorded as closed only
// after all of them succeed.
func (n *Netplane) CloseAttempt(ctx context.Context, workspace, sessionID, device, run, attempt string) error {
	if handled, err := n.closeHostRouteAttempt(ctx, workspace, sessionID, device, run, attempt); handled || err != nil {
		return err
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if l == nil {
		n.mu.Unlock()
		return n.closeRecoveredRunEndpoints(ctx, workspace, sessionID, device, run, attempt)
	}
	if l.session.WorkspaceID != workspace || l.session.DeviceID != device {
		n.mu.Unlock()
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if isExplicitProxyCapture(l.session) {
		n.mu.Unlock()
		_, err := n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool {
			return b != nil && b.Info.OwnerScope == "run" && b.Info.OwnerID == run && b.Info.AttemptID == attempt
		})
		return err
	}
	e := l.endpoints[attempt]
	if e == nil {
		n.mu.Unlock()
		return n.closeRecoveredRunEndpoints(ctx, workspace, sessionID, device, run, attempt)
	}
	if e.info.WorkspaceID != workspace || e.info.RunID != run || e.info.DeviceID != device {
		n.mu.Unlock()
		return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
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
		cleanupErr = errors.Join(cleanupErr, errors.New("NETWORK_ENDPOINT_LISTENER_UNCONFIRMED"), ctx.Err())
	}
	_, bindingErr := n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool {
		return b != nil && b.Info.EndpointID == identity.EndpointID
	})
	cleanupErr = errors.Join(cleanupErr, bindingErr)

	if cleanupErr == nil {
		persist, cancel := capturePersistence(ctx)
		cleanupErr = n.markEndpointClosed(persist, workspace, identity)
		cancel()
	}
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

func (n *Netplane) closeRecoveredRunEndpoints(ctx context.Context, workspace, sessionID, device, run, attempt string) error {
	endpoints, err := n.RunEndpoints(ctx, workspace, run, device)
	if err != nil {
		return err
	}
	var result error
	found := false
	for _, endpoint := range endpoints {
		if attempt != "" && endpoint.AttemptID != attempt || endpoint.SessionID != sessionID || endpoint.DeviceID != device {
			continue
		}
		found = true
		if endpoint.State == "closed" {
			continue
		}
		if err := n.closeAttemptRouteAndCapture(ctx, workspace, endpoint); err != nil {
			result = errors.Join(result, err)
			continue
		}
		persist, cancel := capturePersistence(ctx)
		err := n.markEndpointClosed(persist, workspace, endpoint)
		cancel()
		result = errors.Join(result, err)
	}
	if !found {
		return nil
	}
	return result
}

func (n *Netplane) closeAttemptRouteAndCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) error {
	var result error
	if _, err := n.detachIOSAttemptCapture(ctx, workspace, endpoint); err != nil {
		result = errors.Join(result, err)
	}
	if _, err := n.closeAttemptCapture(ctx, workspace, endpoint); err != nil {
		result = errors.Join(result, err)
	}
	if endpoint.RouteID == "" {
		return result
	}
	if n.Routes == nil {
		return errors.Join(result, errors.New("PROXY_ENDPOINT_ROUTE_CLOSE_UNCONFIRMED"))
	}
	routeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, err := n.Routes.Close(routeCtx, workspace, endpoint.RouteID)
	cancel()
	return errors.Join(result, err)
}

func (n *Netplane) markEndpointClosed(ctx context.Context, workspace string, identity contracts.NetworkAttemptEndpoint) error {
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", identity.EndpointID, workspace, &stored)
	if err != nil {
		return err
	}
	if stored.EndpointID != identity.EndpointID || stored.SessionID != identity.SessionID ||
		stored.DeviceID != identity.DeviceID || stored.RunID != identity.RunID || stored.AttemptID != identity.AttemptID {
		return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
	}
	if stored.State == "closed" {
		return nil
	}
	stored.State, stored.ClosedAt = "closed", store.Now()
	docs := []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}}
	var resource contracts.ResourceClosure
	resourceRevision, readErr := n.DB.GetInWorkspace(ctx, "closure", stored.EndpointID, workspace, &resource)
	if readErr == nil {
		resource.Status, resource.ProofRef = "closed", "endpoint-cleaned:"+stored.EndpointID
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, Expected: &resourceRevision})
	} else if !errors.Is(readErr, store.ErrNotFound) {
		return readErr
	}
	return n.DB.Batch(ctx, docs, "network.endpoint_closed", stored.EndpointID, map[string]any{"closed": true})
}

// CloseRun retires all bindings and endpoints owned by one run while leaving
// the Session's manual listener available for its normal restore transition.
func (n *Netplane) CloseRun(ctx context.Context, workspace, sessionID, device, owner string) (contracts.Binding, error) {
	n.mu.Lock()
	listener := n.listeners[sessionID]
	if listener != nil && (listener.session.WorkspaceID != workspace || listener.session.DeviceID != device) {
		n.mu.Unlock()
		return contracts.Binding{}, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	n.mu.Unlock()
	if listener == nil {
		var session Session
		if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
			return contracts.Binding{}, err
		}
		if session.DeviceID != device || session.Owner.Kind != "run" || session.Owner.RunID != owner {
			return contracts.Binding{}, errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
		if err := n.closeHostRouteRunProducers(ctx, workspace, sessionID, device, owner); err != nil {
			return contracts.Binding{}, err
		}
		if isHostRouteCapture(session) {
			return contracts.Binding{}, nil
		}
		return contracts.Binding{}, n.closeSession(ctx, workspace, sessionID, true)
	}
	n.mu.Lock()
	if n.listeners[sessionID] != listener {
		n.mu.Unlock()
		return contracts.Binding{}, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	endpoints := []contracts.NetworkAttemptEndpoint{}
	for _, endpoint := range listener.endpoints {
		if endpoint.info.RunID == owner {
			endpoints = append(endpoints, endpoint.info)
		}
	}
	n.mu.Unlock()

	var result error
	sources, err := n.RunSourceClients(ctx, workspace, owner, device)
	result = errors.Join(result, err)
	for _, source := range sources {
		_, err := n.closeHostRouteAttempt(ctx, workspace, sessionID, device, owner, source.AttemptID)
		result = errors.Join(result, err)
	}
	for _, endpoint := range endpoints {
		result = errors.Join(result, n.CloseAttempt(ctx, workspace, sessionID, device, owner, endpoint.AttemptID))
	}
	result = errors.Join(result, n.closeIOSPacketRunCapture(ctx, workspace, sessionID, owner))
	binding, err := n.closeBindings(ctx, listener, owner)
	result = errors.Join(result, err)
	if result == nil {
		result = n.closeHostRouteRunProducers(ctx, workspace, sessionID, device, owner)
	}
	return binding, result
}
