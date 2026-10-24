package authz

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/store"
)

func TestAttemptRevocationReadsOnlyUnrevokedExactWorkspaceOwner(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	for _, row := range []struct {
		id, workspace, attempt string
		revoked                bool
	}{
		{"first", "w", "target", false},
		{"second", "w", "target", false},
		{"already-revoked", "w", "target", true},
		{"other-attempt", "w", "other", false},
		{"other-workspace", "other", "target", false},
	} {
		p := Principal{ID: row.id, Kind: "worker", AttemptID: row.attempt, Workspaces: []string{row.workspace}, Revoked: row.revoked}
		if err := db.Put(ctx, "principal", p.ID, row.workspace, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Put(ctx, "principal", "unrelated-malformed", "w", map[string]any{"id": []string{"not-a-principal"}, "attemptId": "unrelated"}); err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeAttempt(ctx, "target", "w"); err != nil {
		t.Fatal("unrelated historical principal blocked exact revocation", err)
	}
	for _, id := range []string{"first", "second", "already-revoked", "other-attempt", "other-workspace"} {
		var principal Principal
		if _, err := db.Get(ctx, "principal", id, &principal); err != nil {
			t.Fatal(err)
		}
		want := id == "first" || id == "second" || id == "already-revoked"
		if principal.Revoked != want {
			t.Fatal("revocation crossed attempt/workspace ownership", id, principal)
		}
	}
	before, err := db.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeAttempt(ctx, "target", "w"); err != nil {
		t.Fatal(err)
	}
	if after, err := db.Seq(ctx); err != nil || after != before {
		t.Fatal("idempotent revocation rewrote already-closed credentials", before, after, err)
	}
	if err := a.RevokeAttempts(ctx, []string{"target", "other", "absent"}, "w"); err != nil {
		t.Fatal("explicit multi-attempt revocation failed", err)
	}
	for _, id := range []string{"other-attempt", "other-workspace"} {
		var principal Principal
		if _, err := db.Get(ctx, "principal", id, &principal); err != nil || principal.Revoked != (id == "other-attempt") {
			t.Fatal("batch revocation missed a selected attempt or crossed workspace", id, principal, err)
		}
	}
}
