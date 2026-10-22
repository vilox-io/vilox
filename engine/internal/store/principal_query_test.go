package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPrincipalTokenLookupUsesExactIndexAndTracksDocumentChanges(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	tokenHash := strings.Repeat("a", 64)
	rotatedHash := strings.Repeat("b", 64)
	if err := s.Put(ctx, "principal", "current", "w", map[string]any{"id": "current", "tokenHash": tokenHash}); err != nil {
		t.Fatal(err)
	}
	// Neither unrelated invalid fields nor damaged JSON may poison another
	// principal's lookup. The expression index leaves damaged JSON unselected.
	if err := s.Put(ctx, "principal", "unrelated", "w", map[string]any{"id": []string{"invalid"}, "tokenHash": "unrelated"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO docs(kind,id,workspace,body,created) VALUES('principal','damaged','w',?,?)", []byte("{broken"), Now()); err != nil {
		t.Fatal(err)
	}
	var value struct {
		ID        string `json:"id"`
		TokenHash string `json:"tokenHash"`
	}
	revision, err := s.PrincipalByTokenHash(ctx, tokenHash, &value)
	if err != nil || value.ID != "current" || value.TokenHash != tokenHash {
		t.Fatal("lookup did not isolate the exact principal", value, err)
	}
	rows, err := s.readDB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+principalByTokenSQL, tokenHash)
	if err != nil {
		t.Fatal(err)
	}
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if !strings.Contains(plan, "SEARCH docs USING INDEX docs_principal_token (<expr>=?)") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatal("principal lookup scans or sorts unrelated history", plan)
	}
	bad := revision + 1
	if err := s.Batch(ctx, []Doc{{Kind: "principal", ID: "current", Workspace: "w", Value: map[string]any{"id": "current", "tokenHash": rotatedHash}, Expected: &bad}}, "principal.rotated", "current", nil); !errors.Is(err, ErrConflict) {
		t.Fatal("failed CAS accepted a token rotation", err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, tokenHash, &value); err != nil {
		t.Fatal("failed CAS changed the token index", err)
	}
	if err := s.Put(ctx, "principal", "current", "w", map[string]any{"id": "current", "tokenHash": rotatedHash}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, tokenHash, &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("old token remained after rotation", err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, rotatedHash, &value); err != nil || value.TokenHash != rotatedHash {
		t.Fatal("new token missing after rotation", value, err)
	}
	if err := s.Put(ctx, "principal", "duplicate", "other", map[string]any{"id": "duplicate", "tokenHash": rotatedHash}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, rotatedHash, &value); !errors.Is(err, ErrPrincipalTokenAmbiguous) {
		t.Fatal("duplicate token selected an arbitrary workspace principal", err)
	}
	var duplicate map[string]any
	duplicateRevision, err := s.Get(ctx, "principal", "duplicate", &duplicate)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Batch(ctx, []Doc{{Kind: "principal", ID: "duplicate", Workspace: "other", Expected: &duplicateRevision, Delete: true}}, "principal.deleted", "duplicate", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, rotatedHash, &value); err != nil || value.ID != "current" {
		t.Fatal("deletion left a stale token index entry", value, err)
	}
	before, err := s.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.Seq(ctx)
	if err != nil || after != before {
		t.Fatal("index installation published an authoritative change", before, after, err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, rotatedHash, &value); err != nil || value.ID != "current" {
		t.Fatal("reopen lost the derived lookup", value, err)
	}
}

func TestPrincipalTokenLookupUsesCallerReadSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Put(ctx, "principal", "p", "w", map[string]any{"tokenHash": "old", "revoked": false}); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		var value map[string]any
		if _, err := s.PrincipalByTokenHash(snapshot, "old", &value); err != nil {
			return nil, err
		}
		if err := s.Put(ctx, "principal", "p", "w", map[string]any{"tokenHash": "new", "revoked": true}); err != nil {
			return nil, err
		}
		if _, err := s.PrincipalByTokenHash(snapshot, "old", &value); err != nil || value["revoked"] != false {
			t.Fatal("lookup escaped the captured SQLite view", value, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var current map[string]any
	if _, err := s.PrincipalByTokenHash(ctx, "old", &current); !errors.Is(err, ErrNotFound) {
		t.Fatal("fresh lookup retained the old snapshot", err)
	}
	if _, err := s.PrincipalByTokenHash(ctx, "new", &current); err != nil || current["revoked"] != true {
		t.Fatal("fresh lookup missed committed revocation", current, err)
	}
}
