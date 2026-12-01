package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"log/slog"
	"time"
)

// Closing a Session stops its listener, closes its producers and removes the
// device-side capture configuration. Successful teardown ends the Session,
// including Engine shutdown and restart recovery; pausing is only an explicit
// Resume/Borrow transition. A local error never leaves the Session half-open;
// the remaining cleanup still runs, the old state is preserved and the failure
// is reported.
func (n *Netplane) closeSession(ctx context.Context, workspace, id string, shutdown bool) (resultErr error) {
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &session); err != nil {
		return err
	}
	if !shutdown && session.Owner.RunID != "" {
		return errors.New("SESSION_BORROWED")
	}

	var sourceErr error
	for _, closeSource := range []func(context.Context, string, string, bool) error{
		n.closeHostCaptureSessionCapture, n.closeHostRouteSessionCapture, n.closeHarmonySessionCapture,
		n.closeAndroidCapture, n.closeSessionAttemptCaptures, n.closeIOSPacketSessionCapture,
	} {
		if err := closeSource(ctx, workspace, id, shutdown); err != nil {
			slog.Warn("network capture source close failed", "sessionId", id, "error", err)
			sourceErr = errors.Join(sourceErr, err)
		}
	}
	if err := n.CloseIOSPreparations(ctx, workspace, id); err != nil {
		slog.Warn("ios preparation close failed", "sessionId", id, "error", err)
		sourceErr = errors.Join(sourceErr, err)
	}

	n.mu.Lock()
	l := n.listeners[id]
	if l != nil {
		l.closing = true
		l.retiring = true
	}
	var endpoints []contracts.NetworkAttemptEndpoint
	if l != nil {
		for _, e := range l.endpoints {
			endpoints = append(endpoints, e.info)
		}
	}
	n.mu.Unlock()

	var closeErr error
	if l != nil {
		_ = l.net.Close()
		_ = l.server.Close()
		select {
		case <-l.serveDone:
		case <-ctx.Done():
			closeErr = errors.Join(closeErr, errors.New("NETWORK_LISTENER_STOP_UNCONFIRMED"), ctx.Err())
		}
		for _, e := range endpoints {
			closeErr = errors.Join(closeErr, n.CloseAttempt(ctx, e.WorkspaceID, e.SessionID, e.DeviceID, e.RunID, e.AttemptID))
		}
		_, producerErr := n.closeBindings(ctx, l, "")
		closeErr = errors.Join(closeErr, producerErr)
	}
	if session.RouteID != "" {
		if n.Routes == nil {
			closeErr = errors.Join(closeErr, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE"))
		} else {
			persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, routeErr := n.Routes.Close(persist, workspace, session.RouteID)
			cancel()
			closeErr = errors.Join(closeErr, routeErr)
		}
	}

	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if sourceErr == nil && closeErr == nil {
		var final Session
		revision, err := n.DB.GetInWorkspace(persist, "network_session", id, workspace, &final)
		if err == nil {
			final.State = "ended"
			final.Capture.State = "closed"
			err = n.DB.Batch(persist, []store.Doc{{Kind: "network_session", ID: id, Workspace: workspace, Value: final, Expected: &revision}}, "network.closed", id, nil)
		}
		closeErr = errors.Join(closeErr, err)
	}

	n.mu.Lock()
	if l != nil && n.listeners[id] == l {
		delete(n.listeners, id)
		l.closing = false
	}
	n.mu.Unlock()
	return errors.Join(sourceErr, closeErr)
}

func (n *Netplane) closeBindings(ctx context.Context, l *listener, owner string) (contracts.Binding, error) {
	return n.closeSelectedBindings(ctx, l, owner, func(b *runtimeBinding) bool {
		return b != nil && (owner == "" || (b.Info.OwnerScope == "run" && b.Info.OwnerID == owner))
	})
}

func (n *Netplane) closeSelectedBindings(ctx context.Context, l *listener, owner string, matches func(*runtimeBinding) bool) (contracts.Binding, error) {
	n.mu.Lock()
	selected := map[*runtimeBinding]bool{}
	for _, b := range l.pending {
		if matches(b) {
			selected[b] = true
		}
	}
	if matches(l.current) {
		selected[l.current] = true
		found := false
		for _, b := range l.pending {
			if b == l.current {
				found = true
			}
		}
		if !found {
			l.pending = append(l.pending, l.current)
		}
		l.current = nil
	}
	for _, e := range l.endpoints {
		if selected[e.current] {
			e.current = nil
		}
	}
	bindings := []*runtimeBinding{}
	for b := range selected {
		bindings = append(bindings, b)
	}
	connections := []*boundConn{}
	for c := range l.conns {
		if selected[c.binding] {
			connections = append(connections, c)
		}
	}
	n.mu.Unlock()
	if len(bindings) == 0 {
		return contracts.Binding{}, nil
	}
	for _, b := range bindings {
		b.stop()
		b.Transport.CloseIdleConnections()
	}
	for _, c := range connections {
		c.closeOwnedResource()
		c.finishSource()
	}
	var closureErr error
	waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer waitCancel()
	for _, b := range bindings {
		if b.Active.done == nil {
			continue
		}
		select {
		case <-b.Active.done:
		case <-waitCtx.Done():
			closureErr = errors.Join(closureErr, errors.New("NETWORK_PRODUCER_UNRESOLVED"), waitCtx.Err())
		}
	}
	if closureErr != nil {
		return contracts.Binding{}, closureErr
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	docs := []store.Doc{}
	var result contracts.Binding
	for _, b := range bindings {
		recordings, err := n.cancelRecordingDocs(persist, l.workspaceID, b)
		if err != nil {
			closureErr = errors.Join(closureErr, err)
		} else {
			docs = append(docs, recordings...)
		}
		b.Info.Ready = false
		b.Info.State = "sealed"
		b.Info.ClosedAt = store.Now()
		result = b.Info
		docs = append(docs, store.Doc{Kind: "binding", ID: b.Info.BindingID, Workspace: l.workspaceID, Value: b.Info})
	}
	writeErr := n.DB.Batch(persist, docs, "network.bindings_retired", result.BindingID, map[string]any{"ownerId": owner})
	if writeErr == nil {
		remaining := []*runtimeBinding{}
		for _, b := range l.pending {
			if !selected[b] {
				remaining = append(remaining, b)
			}
		}
		l.pending = remaining
		for _, c := range connections {
			delete(l.conns, c)
		}
	}
	result.Environment = cloneNetworkEnvironment(result.Environment)
	return result, errors.Join(closureErr, writeErr)
}
