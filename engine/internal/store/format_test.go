package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOldLayoutIsRejectedWithoutMigrationOrObjectDeletion(t *testing.T) {
	root := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(root, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec("CREATE TABLE docs(kind TEXT,body BLOB); INSERT INTO docs VALUES('prior',X'010203')"); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	legacyObject := filepath.Join(root, "objects", "keep")
	if err = os.Mkdir(filepath.Dir(legacyObject), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(legacyObject, []byte("prior actual object"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if current, err := Open(root); !errors.Is(err, ErrUnsupportedStateFormat) || current != nil {
		t.Fatal("old layout was silently accepted", err)
	}
	after, err := os.ReadFile(filepath.Join(root, "state.sqlite"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("old authoritative DB was rewritten", err)
	}
	if data, err := os.ReadFile(legacyObject); err != nil || string(data) != "prior actual object" {
		t.Fatal("old objects were mutated", err)
	}
}

func TestFreshFormatAndDurabilitySettingsAreActuallyReadBack(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version string
	if err := s.DB.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("actual SQLite runtime=%s", version)
	var format string
	if err := s.DB.QueryRow("SELECT format FROM state_format WHERE id=1").Scan(&format); err != nil || format != StateFormat {
		t.Fatal(format, err)
	}
	if err := verifyWriterSettings(s.DB); err != nil {
		t.Fatal(err)
	}
	if _, err := s.readDB.Exec("CREATE TABLE must_not_exist(value)"); err == nil {
		t.Fatal("read pool was writable")
	}
	if err := s.DispatchError(); err != nil {
		t.Fatal("read-only rejection poisoned the writer", err)
	}
	if err := s.Put(context.Background(), "fact", "after-read-rejection", "w", map[string]any{"value": 1}); err != nil {
		t.Fatal(err)
	}
}

func TestReadSnapshotStaysCoherentWhileSingleWriterCommits(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.Put(ctx, "fact", "snapshot", "w", map[string]any{"value": "before"}); err != nil {
		t.Fatal(err)
	}
	value, _, err := s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		var first map[string]any
		if _, err := s.Get(snapshot, "fact", "snapshot", &first); err != nil {
			return nil, err
		}
		if err := s.Put(ctx, "fact", "snapshot", "w", map[string]any{"value": "after"}); err != nil {
			return nil, err
		}
		var again map[string]any
		if _, err := s.Get(snapshot, "fact", "snapshot", &again); err != nil {
			return nil, err
		}
		return again["value"], nil
	})
	if err != nil || value != "before" {
		t.Fatal("live writer changed the reader's snapshot", value, err)
	}
	var after map[string]any
	if _, err := s.Get(ctx, "fact", "snapshot", &after); err != nil || after["value"] != "after" {
		t.Fatal(after, err)
	}
}
