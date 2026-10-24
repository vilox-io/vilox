package authz

import (
	"context"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/store"
)

func TestIndexedAuthenticationReadsCurrentRevocationRotationAndParent(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := New(s)
	parent := Principal{ID: "parent", Kind: "cli", Scopes: []string{"view", "run"}, Workspaces: []string{"w"}, TokenHash: Hash("parent-token")}
	child := Principal{ID: "child", ParentID: parent.ID, Kind: "program", Scopes: []string{"run"}, Workspaces: []string{"w"}, TokenHash: Hash("child-token"), ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)}
	put := func(p Principal) {
		t.Helper()
		if err := s.Put(ctx, "principal", p.ID, "w", p); err != nil {
			t.Fatal(err)
		}
	}
	put(parent)
	put(child)
	if err := s.Put(ctx, "principal", "broken-unrelated", "other", map[string]any{"id": []string{"invalid"}, "tokenHash": Hash("unrelated-token")}); err != nil {
		t.Fatal(err)
	}
	if p, err := a.Authenticate(ctx, "Bearer child-token"); err != nil || p.ID != child.ID || !p.Has("run", "w") || p.Has("run", "other") || p.Has("view", "w") {
		t.Fatal("exact authentication changed scope or read unrelated corruption", p, err)
	}
	child.Revoked = true
	put(child)
	if _, err := a.Authenticate(ctx, "Bearer child-token"); err == nil || err.Error() != "UNAUTHENTICATED" {
		t.Fatal("revocation was not visible immediately", err)
	}
	child.Revoked = false
	child.TokenHash = Hash("rotated-token")
	put(child)
	if _, err := a.Authenticate(ctx, "Bearer child-token"); err == nil || err.Error() != "UNAUTHENTICATED" {
		t.Fatal("rotation left the old token active", err)
	}
	if _, err := a.Authenticate(ctx, "Bearer rotated-token"); err != nil {
		t.Fatal("rotation did not activate the current token", err)
	}
	parent.Scopes = []string{"view"}
	put(parent)
	if p, err := a.Authenticate(ctx, "Bearer rotated-token"); err != nil || p.Has("run", "w") || p.Has("view", "w") {
		t.Fatal("program retained a capability withdrawn from its parent", p, err)
	}
	parent.Scopes = []string{"view", "run"}
	parent.Revoked = true
	put(parent)
	if _, err := a.Authenticate(ctx, "Bearer rotated-token"); err == nil || err.Error() != "CREDENTIAL_REVOKED" {
		t.Fatal("parent revocation was not visible immediately", err)
	}
	parent.Revoked = false
	put(parent)
	for _, expiry := range []string{time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano), "invalid-expiry"} {
		child.ExpiresAt = expiry
		put(child)
		if _, err := a.Authenticate(ctx, "Bearer rotated-token"); err == nil || err.Error() != "CREDENTIAL_EXPIRED" {
			t.Fatal("expired or malformed expiry authenticated", expiry, err)
		}
	}
	child.ExpiresAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	put(child)
	if _, err := a.Authenticate(ctx, "Bearer rotated-token"); err != nil {
		t.Fatal(err)
	}
	duplicate := child
	duplicate.ID = "duplicate"
	duplicate.Revoked = true
	put(duplicate)
	if _, err := a.Authenticate(ctx, "Bearer rotated-token"); !errors.Is(err, store.ErrPrincipalTokenAmbiguous) {
		t.Fatal("duplicate hash selected an arbitrary principal", err)
	}
	for _, header := range []string{"", "Basic rotated-token", "Bearer unknown-token"} {
		if _, err := a.Authenticate(ctx, header); err == nil || err.Error() != "UNAUTHENTICATED" {
			t.Fatal("invalid authentication header accepted", err)
		}
	}
}
