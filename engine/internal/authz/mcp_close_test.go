package authz

import (
	"context"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/store"
)

func TestMCPClosureRevokesBeforeDrainingAndRejectsLateAdmission(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	ctx := context.Background()
	token := Token()
	p := Principal{ID: "session", Kind: "mcp", Scopes: []string{"view"}, Workspaces: []string{"w"}, TokenHash: Hash(token)}
	if err := db.Put(ctx, "principal", p.ID, "w", p); err != nil {
		t.Fatal(err)
	}

	first, err := a.BeginMCPRequest(ctx, p, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.BeginMCPRequest(ctx, p, false)
	if err != nil {
		t.Fatal("ordinary RPCs serialized", err)
	}
	closeDone, err := a.BeginMCPRequest(ctx, p, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CloseMCP(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, "Bearer "+token); err == nil {
		t.Fatal("closing principal still authenticated")
	}
	waiting := make(chan error, 1)
	go func() { waiting <- a.DrainMCPRequests(ctx, p) }()
	first()
	select {
	case err := <-waiting:
		t.Fatal("close did not join the second admitted call", err)
	default:
	}
	blocked, cancel := context.WithCancel(ctx)
	cancel()
	if finish, err := a.BeginMCPRequest(blocked, p, false); !errors.Is(err, context.Canceled) {
		if finish != nil {
			finish()
		}
		t.Fatal(err)
	}
	second()
	select {
	case err := <-waiting:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("drain did not finish")
	}
	closeDone()
	if finish, err := a.BeginMCPRequest(ctx, p, false); err == nil {
		finish()
		t.Fatal("stale authenticated request admitted after revoke")
	}
}
func TestMCPDrainHonorsClosingCallerDeadlineWithoutClaimingResourceClosure(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	ctx := context.Background()
	token, err := a.Client(ctx, "session", "mcp-device", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	finish, err := a.BeginMCPRequest(ctx, p, false)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	done, err := a.BeginMCPRequest(ctx, p, true)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err := a.CloseMCP(ctx, p); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.DrainMCPRequests(canceled, p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var saved Principal
	if _, err := db.Get(ctx, "principal", p.ID, &saved); err != nil || !saved.Revoked {
		t.Fatal(saved, err)
	}
}

func TestRejectedSelfCloseCannotDetachAlreadyAdmittedCalls(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	ctx := context.Background()
	p := Principal{ID: "session", Kind: "mcp", Workspaces: []string{"w"}, Scopes: []string{"view"}, TokenHash: Hash(Token())}
	if err := db.Put(ctx, "principal", p.ID, "w", p); err != nil {
		t.Fatal(err)
	}
	first, err := a.BeginMCPRequest(ctx, p, false)
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := a.BeginMCPRequest(ctx, p, true)
	if err != nil {
		t.Fatal(err)
	}
	// A later scope check can reject close before it revokes anything.
	rejected()
	closeDone, err := a.BeginMCPRequest(ctx, p, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDone()
	if err := a.CloseMCP(ctx, p); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.DrainMCPRequests(canceled, p); !errors.Is(err, context.Canceled) {
		t.Fatal("earlier admitted call was detached by a rejected close", err)
	}
	first()
	if err := a.DrainMCPRequests(ctx, p); err != nil {
		t.Fatal(err)
	}
}
