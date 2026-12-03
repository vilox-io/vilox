package netplane

import (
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
