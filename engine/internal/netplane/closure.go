package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

func (n *Netplane) Configured(device string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.listeners[device] != nil
}

// CloseRun retires every binding of this run, including an earlier activation
// that failed to drain. Listener ownership remains available for later restore.
func (n *Netplane) CloseRun(ctx context.Context, device, owner string) (contracts.Binding, error) {
	n.mu.Lock()
	listener := n.listeners[device]
	n.mu.Unlock()
	if listener == nil {
		return contracts.Binding{}, nil
	}
	return n.closeBindings(ctx, listener, owner)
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
		c.Close()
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
	n.mu.Lock()
	defer n.mu.Unlock()
	docs := []store.Doc{}
	var result contracts.Binding
	for _, b := range bindings {
		b.Info.Ready = false
		resource := lifecycle.BindingResource(b.Info)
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
	if closureErr == nil {
		remaining := []*runtimeBinding{}
		for _, b := range l.pending {
			if !selected[b] {
				remaining = append(remaining, b)
			}
		}
		l.pending = remaining
	}
	// Closing facts survive cancellation of the original caller.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	writeErr := n.DB.Batch(persist, docs, "network.bindings_retired", result.BindingID, map[string]any{"ownerId": owner, "closed": closureErr == nil})
	return result, errors.Join(closureErr, writeErr)
}
