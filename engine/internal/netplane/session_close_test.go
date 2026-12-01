package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"path/filepath"
	"testing"
)

func netplaneTestStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func putSession(t *testing.T, db *store.Store, session contracts.NetworkSession) {
	t.Helper()
	if err := db.Put(context.Background(), "network_session", session.SessionID, session.WorkspaceID, session); err != nil {
		t.Fatal(err)
	}
}

func loadSession(t *testing.T, db *store.Store, workspace, id string) contracts.NetworkSession {
	t.Helper()
	var session contracts.NetworkSession
	if _, err := db.GetInWorkspace(context.Background(), "network_session", id, workspace, &session); err != nil {
		t.Fatal(err)
	}
	return session
}

func TestCloseSessionEndsAfterSuccessfulShutdownTeardown(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	workspace, id := "workspace_test", "session_test"
	putSession(t, db, contracts.NetworkSession{
		SessionID: id, WorkspaceID: workspace, DeviceID: "device_test", State: "paused", Generation: "1",
		Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
	})
	if err := n.closeSession(ctx, workspace, id, true); err != nil {
		t.Fatal(err)
	}
	session := loadSession(t, db, workspace, id)
	if session.State != "ended" || session.Capture.State != "closed" {
		t.Fatalf("successful teardown did not end the session: %#v", session)
	}
}

func TestCloseSessionKeepsStateWhenResourceTeardownFails(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	workspace, id := "workspace_test", "session_test"
	putSession(t, db, contracts.NetworkSession{
		SessionID: id, WorkspaceID: workspace, DeviceID: "device_test", State: "paused", Generation: "1",
		RouteID: "route_missing",
		Owner:   contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
	})
	if err := n.closeSession(ctx, workspace, id, true); err == nil {
		t.Fatal("unclosed route was reported as successful teardown")
	}
	session := loadSession(t, db, workspace, id)
	if session.State != "paused" {
		t.Fatalf("failed teardown changed session state: %#v", session)
	}
}

func TestCloseSessionPreservesBorrowedRunOwner(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	workspace, id := "workspace_test", "session_test"
	putSession(t, db, contracts.NetworkSession{
		SessionID: id, WorkspaceID: workspace, DeviceID: "device_test", State: "paused", Generation: "1",
		Owner: contracts.NetworkSessionOwner{Kind: "run", RunID: "run_test"},
	})
	if err := n.closeSession(ctx, workspace, id, false); err == nil || err.Error() != "SESSION_BORROWED" {
		t.Fatalf("borrowed session close error = %v", err)
	}
	session := loadSession(t, db, workspace, id)
	if session.State != "paused" || session.Owner.RunID != "run_test" {
		t.Fatalf("borrowed session was changed: %#v", session)
	}
}

func TestRecoveryEndsSessionsLeftByPreviousProcess(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	workspace, id := "workspace_test", "session_test"
	putSession(t, db, contracts.NetworkSession{
		SessionID: id, WorkspaceID: workspace, DeviceID: "device_test", State: "paused", Generation: "1",
		Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
	})
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	session := loadSession(t, db, workspace, id)
	if session.State != "ended" {
		t.Fatalf("recovery left a dead session in state %q", session.State)
	}
}
