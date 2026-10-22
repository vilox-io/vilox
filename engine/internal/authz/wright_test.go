package authz

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"testing"
)

func TestWrightCommandCredentialIsScopedNonHumanAndRevocable(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db, privacy.NewMemoryKeys())
	for _, id := range []string{"one", "two"} {
		if err := db.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Root: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	token, err := a.Client(ctx, "cli", "cli", []string{"view", "run", "control.manual", "policy.admin"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := a.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := a.DelegateWright(ctx, parent, "one")
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if child.Kind != "wright" || !child.Has("run", "one") || child.Has("run", "two") || child.Has("control.manual", "one") || child.Require("run", "one", true) == nil {
		t.Fatal("delegated author command received broader authority", child)
	}
	if _, err := a.DelegateWright(ctx, child, "one"); err == nil {
		t.Fatal("author credential delegated another host credential")
	}
	if err := a.RevokeWright(ctx, parent, "two", child.ID); err == nil {
		t.Fatal("other workspace revoked credential")
	}
	if err := a.RevokeWright(ctx, parent, "one", child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string)); err == nil {
		t.Fatal("exited command retained host authority")
	}
}
