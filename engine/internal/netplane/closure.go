package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

type sessionClose struct {
	done chan struct{}
	err  error
}

// Selection binds an existing session to its workspace and device. Whether its
// listener can be borrowed is checked later by Borrow in that device's lane.
func (n *Netplane) ValidateSessionSelection(ctx context.Context, workspace, sessionID, device string) error {
	var session contracts.NetworkSession
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errors.New("NETWORK_SESSION_SELECTION_INVALID")
		}
		return err
	}
	if session.SessionID != sessionID || session.DeviceID != device || device == "" {
		return errors.New("NETWORK_SESSION_SELECTION_INVALID")
	}
	// Run admission consumes the same computed lifecycle as the external
	// projection: carrier_lost (including an Engine restart), rebinding,
	// authorization_required and cut_pending never start a Run.
	lifecycle, _, _, err := n.NetworkTestLifecycle(ctx, session)
	if err != nil {
		return err
	}
	return lifecycle.AdmissionError()
}

func (n *Netplane) Configured(workspace, sessionID, device string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[sessionID]
	return !n.shuttingDown && listenerLive(l) && l.session.WorkspaceID == workspace && l.session.DeviceID == device && l.session.State == "active" && l.session.Owner.RunID == ""
}

// Keep the retiring session registered until its producers and exact route
// have been reconciled. Other sessions retain their independent listeners.
func (n *Netplane) closeSession(ctx context.Context, workspace, id string, shutdown bool) (resultErr error) {
	lifecycle, owner, lifecycleErr := n.beginSessionLifecycleClose(ctx, id)
	if lifecycleErr != nil || !owner {
		return lifecycleErr
	}
	ctx = markSessionLifecycleClose(ctx, id)
	defer func() { n.finishSessionLifecycleClose(id, lifecycle, resultErr) }()
	defer n.beginClosure(id)()

	// Refuse a borrowed Session before detaching its live source. Prepare and
	// Borrow hold the operation side of this per-Session lifecycle gate for
	// their complete mutation, so ownership cannot change underneath the source
	// closers below. Closure proof is checked after those closers do their work.
	n.mu.Lock()
	var claimedSession Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &claimedSession); err != nil {
		n.mu.Unlock()
		return err
	}
	if !shutdown && claimedSession.Owner.RunID != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	n.mu.Unlock()

	// Every source closer runs in this one closure. A failing source never
	// skips the other sources or the local listener/producer/route below; it
	// is a still-possible device-side effect and keeps the Cut blocked.
	var sourceErr error
	for _, closeSource := range []func(context.Context, string, string, bool) error{
		n.closeHostCaptureSessionCapture, n.closeHostRouteSessionCapture, n.closeHarmonySessionCapture,
		n.closeAndroidCapture, n.closeSessionAttemptCaptures, n.closeIOSPacketSessionCapture,
	} {
		sourceErr = errors.Join(sourceErr, closeSource(ctx, workspace, id, shutdown))
	}
	defer func() { resultErr = errors.Join(sourceErr, resultErr) }()
	n.mu.Lock()
	var session Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &session)
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if !shutdown && session.Owner.RunID != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	// A Prepare may win the lock between the pre-close cleanup and this
	// fence. Never retire its listener without the newly claimed proof.
	if _, err := n.captureProofLocked(ctx, session); err != nil {
		n.mu.Unlock()
		return err
	}
	l := n.listeners[session.SessionID]
	if l != nil && l.session.SessionID != id {
		l = nil
	}
	if l != nil && (l.closing || l.captureRestoring) {
		result := l.closeResult
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-result.done:
			return result.err
		}
	}
	if l == nil && session.State == "ended" {
		n.mu.Unlock()
		return n.CloseIOSPreparations(ctx, workspace, id)
	}
	// Unresolved is a durable no-dispatch fence, not a closure claim.
	session.State = "unresolved"
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: id, Workspace: workspace, Value: session, Expected: &revision}}, "network.closing", id, nil); err != nil {
		n.mu.Unlock()
		return err
	}
	restoreNeeded, preparationErr := n.iosPreparationCleanupPending(ctx, workspace, id)
	if preparationErr != nil {
		if l != nil {
			l.session = session
		}
		n.mu.Unlock()
		return preparationErr
	}
	var completion *sessionClose
	if l != nil {
		// Only a pending preparation needs live proxy traffic during restore.
		// Ordinary closure retains its original atomic closing fence/DB wake.
		l.captureRestoring = restoreNeeded
		l.closing = !restoreNeeded
		l.retiring = !restoreNeeded
		completion = &sessionClose{done: make(chan struct{})}
		l.closeResult = completion
		l.session = session
	}
	n.mu.Unlock()
	if restoreNeeded {
		if err := n.CloseIOSPreparations(ctx, workspace, id); err != nil {
			return n.abortIOSPreparationClose(l, completion, err)
		}
	}
	n.mu.Lock()
	if l != nil {
		var latest Session
		_, checkErr := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &latest)
		if n.listeners[id] != l || l.closeResult != completion || !sameSession(l.session, session) || checkErr != nil || !sameSession(latest, session) {
			n.mu.Unlock()
			return n.abortIOSPreparationClose(l, completion, errors.Join(errors.New("NETWORK_SESSION_CHANGED_DURING_IOS_RESTORE"), checkErr))
		}
		l.captureRestoring = false
		l.closing = true
		l.retiring = true
	}
	n.mu.Unlock()
	var closeErr error
	if l != nil {
		_ = l.net.Close()
		_ = l.server.Close()
		select {
		case <-l.serveDone:
		case <-ctx.Done():
			closeErr = errors.New("NETWORK_LISTENER_STOP_UNCONFIRMED")
		}
		n.mu.Lock()
		endpoints := []contracts.NetworkAttemptEndpoint{}
		for _, e := range l.endpoints {
			endpoints = append(endpoints, e.info)
		}
		n.mu.Unlock()
		for _, e := range endpoints {
			closeErr = errors.Join(closeErr, n.CloseAttempt(ctx, e.WorkspaceID, e.SessionID, e.DeviceID, e.RunID, e.AttemptID))
		}
		_, producerErr := n.closeBindings(ctx, l, "")
		closeErr = errors.Join(closeErr, producerErr)
	}
	if session.RouteID != "" {
		if closeErr != nil || n.Routes == nil {
			closeErr = errors.Join(closeErr, errors.New("PROXY_ROUTE_CLOSE_UNCONFIRMED"), n.interruptProxyRoute(session, "PROXY_ROUTE_PRODUCER_OR_MANAGER_UNCONFIRMED"))
		} else {
			persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, routeErr := n.Routes.Close(persist, workspace, session.RouteID)
			cancel()
			closeErr = errors.Join(closeErr, routeErr)
		}
	}
	final := session
	// Local effects (listener, producers, route) are the Cut. Source facts
	// that cannot be re-read only qualify history. Both are written as an
	// explicit outcome; no reader infers them from errorCode text.
	cutErr := errors.Join(sourceErr, closeErr)
	var evidenceErr error
	if cutErr == nil {
		var factsErr error
		final.Capture, factsErr = n.captureClosureFacts(ctx, session)
		if factsErr != nil {
			// The capture facts include device-side source termination; an
			// unreadable termination proof keeps the Cut blocked, never clear.
			cutErr, closeErr = factsErr, factsErr
		}
	}
	if cutErr == nil && session.Capture.ScopeHash != "" && final.Capture.Facts.ResourceIDs != nil &&
		!final.Capture.Facts.RestoreVerified && final.Capture.Facts.SourceTermination == nil {
		evidenceErr = errors.New("EVIDENCE_SOURCE_TERMINATION_UNRECORDED")
	}
	if cutErr == nil {
		final.State = "ended"
		if shutdown {
			final.State = "paused"
		}
	} else if final.Capture.ScopeHash != "" {
		final.Capture.State = "unresolved"
		final.Capture.Facts.ErrorCode = cutErr.Error()
	}
	if final.Capture.ScopeHash != "" {
		final.Capture.Facts.ClosureOutcome = closureOutcome(cutErr, evidenceErr)
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.mu.Lock()
	var latest Session
	latestRevision, readErr := n.DB.GetInWorkspace(persist, "network_session", id, workspace, &latest)
	if readErr != nil || !sameSession(latest, session) {
		closeErr = errors.Join(closeErr, errors.New("NETWORK_SESSION_CHANGED_DURING_CLOSE"), readErr)
	} else {
		closeErr = errors.Join(closeErr, n.DB.Batch(persist, []store.Doc{{Kind: "network_session", ID: id, Workspace: workspace, Value: final, Expected: &latestRevision}}, "network.closed", id, map[string]any{"closed": cutErr == nil}))
	}
	if l != nil {
		if closeErr == nil && n.listeners[session.SessionID] == l {
			delete(n.listeners, session.SessionID)
		}
		l.closing = false
		// Concurrent waiters observe the same Cut as this closer, including a
		// failed source closer whose device-side effect is still possible.
		completion.err = errors.Join(sourceErr, closeErr)
		close(completion.done)
	}
	n.mu.Unlock()
	return closeErr
}

// CloseRun retires every binding of this run, including an earlier activation
// that failed to drain. Listener ownership remains available for later restore.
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
		// The retired listener cannot detach its source. Close that original
		// source before consuming endpoint/route receipts and releasing its hold.
		if isHostCapture(session) {
			if err := n.closeHostCaptureSessionCapture(ctx, workspace, sessionID, true); err != nil {
				return contracts.Binding{}, err
			}
		} else if session.Capture.Facts.Platform == "ios" && !isExplicitProxyCapture(session) {
			if isIOSPacketCapture(session) {
				if err := n.closeIOSPacketSessionCapture(ctx, workspace, sessionID, true); err != nil {
					return contracts.Binding{}, err
				}
			} else {
				if err := n.CloseIOSPreparations(ctx, workspace, sessionID); err != nil {
					return contracts.Binding{}, err
				}
			}
		}
		if err := n.closeRecoveredRunEndpoints(ctx, workspace, sessionID, device, owner, ""); err != nil {
			return contracts.Binding{}, err
		}
		if err := n.closeHostRouteRunProducers(ctx, workspace, sessionID, device, owner); err != nil {
			return contracts.Binding{}, err
		}
		if isHostRouteCapture(session) {
			return contracts.Binding{}, nil // resumeHostRouteRun owns its source return.
		}
		return contracts.Binding{}, n.closeRetiredSessionRoute(ctx, session)
	}
	n.mu.Lock()
	endpoints := []contracts.NetworkAttemptEndpoint{}
	for _, e := range listener.endpoints {
		if e.info.RunID == owner {
			endpoints = append(endpoints, e.info)
		}
	}
	n.mu.Unlock()
	var closeErr error
	sources, sourceErr := n.RunSourceClients(ctx, workspace, owner, device)
	closeErr = errors.Join(closeErr, sourceErr)
	for _, source := range sources {
		_, e := n.closeHostRouteAttempt(ctx, workspace, sessionID, device, owner, source.AttemptID)
		closeErr = errors.Join(closeErr, e)
	}
	for _, e := range endpoints {
		closeErr = errors.Join(closeErr, n.CloseAttempt(ctx, e.WorkspaceID, e.SessionID, device, owner, e.AttemptID))
	}
	closeErr = errors.Join(closeErr, n.closeIOSPacketRunCapture(ctx, workspace, sessionID, owner))
	var captureUnconfirmed *attemptCaptureClosureUnconfirmed
	if errors.As(closeErr, &captureUnconfirmed) {
		return contracts.Binding{}, closeErr
	}
	b, err := n.closeBindings(ctx, listener, owner)
	closeErr = errors.Join(closeErr, err)
	if closeErr == nil {
		closeErr = n.closeHostRouteRunProducers(ctx, workspace, sessionID, device, owner)
	}
	return b, closeErr
}

// With no original listener, Resume ends the manual environment instead of
// activating it again. Its original binding/source must therefore close before
// its route; leaving this until after Resume would strand an ended Session.
func (n *Netplane) closeRetiredSessionRoute(ctx context.Context, expected Session) error {
	if expected.RouteID == "" {
		return nil
	}
	n.mu.Lock()
	var session Session
	_, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &session)
	if err == nil && (!sameSessionControl(session, expected) || n.listeners[session.SessionID] != nil) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if err == nil {
		_, err = n.captureProofLocked(ctx, session)
	}
	if err == nil {
		var binding contracts.Binding
		_, err = n.DB.GetInWorkspace(ctx, "binding", session.BindingID, session.WorkspaceID, &binding)
		if err == nil && (binding.BindingID != session.BindingID || binding.SessionID != session.SessionID || binding.DeviceID != session.DeviceID || binding.OwnerScope != "manual" || binding.OwnerID != session.SessionID || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "") {
			err = errors.New("NETWORK_SESSION_BINDING_RETIREMENT_UNCONFIRMED")
		}
		if err == nil {
			var closure contracts.ResourceClosure
			_, err = n.DB.GetInWorkspace(ctx, "closure", binding.BindingID, session.WorkspaceID, &closure)
			want := bindingResource(binding)
			if err == nil && (closure.ResourceID != want.ResourceID || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || closure.Status != "closed" || closure.ProofRef == "") {
				err = errors.New("NETWORK_SESSION_BINDING_RETIREMENT_UNCONFIRMED")
			}
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	_, err = n.Routes.Close(ctx, session.WorkspaceID, session.RouteID)
	return err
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
	// Cancellation and socket closure happen outside the listener registry lock.
	// enter/stop share a per-binding gate, so zero active handlers is stable.
	for _, b := range bindings {
		b.stop()
		b.Transport.CloseIdleConnections()
	}
	for _, c := range connections {
		c.closeOwnedResource()
		c.finishSource(true)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	var closureErr error
wait:
	for {
		active := int64(0)
		for _, b := range bindings {
			active += b.Active.Load()
		}
		for _, c := range connections {
			if !c.sourceJoined() {
				active++
			}
		}
		if active == 0 {
			break
		}
		select {
		case <-ctx.Done():
			closureErr = errors.New("NETWORK_PRODUCER_UNRESOLVED")
			break wait
		case <-deadline.C:
			closureErr = errors.New("NETWORK_PRODUCER_UNRESOLVED")
			break wait
		case <-ticker.C:
		}
	}
	// Closing facts survive cancellation of the original caller.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	closureErr = errors.Join(closureErr, bindingCleanupResult(bindings))
	for _, c := range connections {
		closureErr = errors.Join(closureErr, c.sourceFailure())
	}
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
		if b.dynamic != nil {
			var head attemptRuleHead
			revision, err := n.DB.GetInWorkspace(persist, "network_attempt_rule_head", b.Info.BindingID, l.workspaceID, &head)
			if err != nil {
				closureErr = errors.Join(closureErr, err)
			} else {
				head.ClosedAt = store.Now()
				docs = append(docs, store.Doc{Kind: "network_attempt_rule_head", ID: b.Info.BindingID, Workspace: l.workspaceID, Value: head, Expected: &revision})
			}
		}
	}
	for _, b := range bindings {
		b.Info.Ready = false
		resource := bindingResource(b.Info)
		if closureErr == nil {
			b.Info.State = "sealed"
			b.Info.ClosedAt = store.Now()
			resource.Status = "closed"
			resource.ProofRef = "sealed-binding:" + b.Info.BindingID
		} else {
			b.Info.State = "unresolved"
			resource.Status = "unresolved"
			resource.Reason = closureErr.Error()
		}
		result = b.Info
		docs = append(docs, store.Doc{Kind: "binding", ID: b.Info.BindingID, Workspace: l.session.WorkspaceID, Value: b.Info}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: l.session.WorkspaceID, Value: resource})
	}
	writeErr := n.DB.Batch(persist, docs, "network.bindings_retired", result.BindingID, map[string]any{"ownerId": owner, "closed": closureErr == nil})
	if closureErr == nil && writeErr == nil {
		// Stopped is not durably closed. Keep these exact producer pointers
		// until their binding and closure receipt commit together so a failed
		// write can be reconciled by the same owner on an explicit retry.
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
