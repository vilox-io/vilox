package netplane

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
)

func TestBorrowDeviceLessManualSession(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	workspace := "workspace_borrow_device_less"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	t.Cleanup(func() { _ = n.Close() })

	session, err := n.Open(ctx, Session{
		WorkspaceID:   workspace,
		Owner:         contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
		Address:       "127.0.0.1:0",
		SourceAddress: "127.0.0.1",
		Rules:         []Rule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	borrowed, err := n.Borrow(ctx, workspace, session.SessionID, "device_a", "run_a")
	if err != nil {
		t.Fatalf("borrow device-less session: %v", err)
	}
	if borrowed != session.SessionID {
		t.Fatalf("borrowed session = %q, want %q", borrowed, session.SessionID)
	}
}

func TestBorrowRejectsDifferentDevice(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	workspace := "workspace_borrow_device_bound"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	t.Cleanup(func() { _ = n.Close() })

	session, err := n.Open(ctx, Session{
		WorkspaceID:   workspace,
		Owner:         contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
		DeviceID:      "device_a",
		Address:       "127.0.0.1:0",
		SourceAddress: "127.0.0.1",
		Rules:         []Rule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Borrow(ctx, workspace, session.SessionID, "device_b", "run_b"); err == nil || err.Error() != "NETWORK_SESSION_DEVICE_MISMATCH" {
		t.Fatalf("borrow device-bound session = %v, want NETWORK_SESSION_DEVICE_MISMATCH", err)
	}
}

func TestBorrowDeviceLessSessionValidatesAnyDevice(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	workspace := "workspace_borrow_device_less_validation"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	t.Cleanup(func() { _ = n.Close() })

	session, err := n.Open(ctx, Session{
		WorkspaceID:   workspace,
		Owner:         contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
		Address:       "127.0.0.1:0",
		SourceAddress: "127.0.0.1",
		Rules:         []Rule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Borrow(ctx, workspace, session.SessionID, "device_a", "run_a"); err != nil {
		t.Fatalf("borrow device-less session: %v", err)
	}
	for _, device := range []string{"device_a", "device_b"} {
		if err := db.Put(ctx, "device", device, workspace, contracts.Device{
			DeviceID: device,
			Presence: contracts.DevicePresence{Status: "present"},
			Control:  contracts.DeviceControl{Status: "connected"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := n.ValidateSessionSelection(ctx, workspace, session.SessionID, device); err != nil {
			t.Fatalf("validate device-less session for %s: %v", device, err)
		}
	}
	if _, err := n.ActivateRun(ctx, workspace, "device_b", "run_a", session.SessionID, "attempt_b", contracts.NetworkEndpointClient{
		DefinitionHash:   "definition_test",
		ClientGeneration: "client_test",
	}, "", nil, contracts.NetworkEnvironment{}); err != nil {
		t.Fatalf("activate device-less session for device_b: %v", err)
	}
}
