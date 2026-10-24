package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"strings"
	"testing"
)

func TestClosureWriteFailureRetainsExactStoppedProducersUntilRetryCommits(t *testing.T) {
	n := setupNet(t)
	session := openMock(t, n, "manual")
	ctx := context.Background()
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	producer := l.current
	n.mu.Unlock()
	resourceID := lifecycle.BindingResource(producer.Info).ResourceID
	// Fail the real transaction after it has written the binding/closure rows.
	// SQLite must roll the entire batch back, not expose a synthetic test hook.
	if _, err := n.DB.DB.ExecContext(ctx, `CREATE TRIGGER reject_binding_retirement BEFORE INSERT ON events WHEN NEW.kind='network.bindings_retired' BEGIN SELECT RAISE(ABORT,'injected retirement commit failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := n.CloseSession(ctx, session.WorkspaceID, session.SessionID); err == nil || !strings.Contains(err.Error(), "injected retirement commit failure") {
		t.Fatal("retirement write did not fail at the requested transaction", err)
	}
	var storedSession Session
	if _, err := n.DB.Get(ctx, "network_session", session.SessionID, &storedSession); err != nil || storedSession.State != "unresolved" {
		t.Fatal("failed retirement settled the session", storedSession, err)
	}
	var storedBinding contracts.Binding
	if _, err := n.DB.Get(ctx, "binding", producer.Info.BindingID, &storedBinding); err != nil || storedBinding.State != "active" || !storedBinding.Ready {
		t.Fatal("failed batch partially published closing facts", storedBinding, err)
	}
	var storedClosure contracts.ResourceClosure
	if _, err := n.DB.Get(ctx, "closure", resourceID, &storedClosure); err != nil || storedClosure.Status != "pending" {
		t.Fatal("failed batch partially closed the obligation", storedClosure, err)
	}
	n.mu.Lock()
	retained := n.listeners[session.SessionID] == l && l.retiring && !l.closing && l.current == nil && len(l.pending) == 1 && l.pending[0] == producer
	n.mu.Unlock()
	if !retained || n.Configured("w", session.SessionID, session.DeviceID) {
		t.Fatal("uncommitted producer was forgotten or advertised usable", retained)
	}
	if producer.enter() {
		producer.Active.Add(-1)
		t.Fatal("retained producer accepted new input")
	}
	if _, err := n.DB.DB.ExecContext(ctx, "DROP TRIGGER reject_binding_retirement"); err != nil {
		t.Fatal(err)
	}
	if err := n.CloseSession(ctx, session.WorkspaceID, session.SessionID); err != nil {
		t.Fatal("exact owner could not persist its previous closing facts", err)
	}
	if _, err := n.DB.Get(ctx, "binding", producer.Info.BindingID, &storedBinding); err != nil || storedBinding.State != "sealed" || storedBinding.Ready || storedBinding.ClosedAt == "" {
		t.Fatal(storedBinding, err)
	}
	if _, err := n.DB.Get(ctx, "closure", resourceID, &storedClosure); err != nil || storedClosure.Status != "closed" || storedClosure.ProofRef != "sealed-binding:"+producer.Info.BindingID {
		t.Fatal(storedClosure, err)
	}
	if _, err := n.DB.Get(ctx, "network_session", session.SessionID, &storedSession); err != nil || storedSession.State != "ended" {
		t.Fatal(storedSession, err)
	}
	n.mu.Lock()
	forgotten := n.listeners[session.SessionID] == nil && len(l.pending) == 0
	n.mu.Unlock()
	if !forgotten {
		t.Fatal("durably closed producer remained reserved")
	}
}
