package main

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/store"
)

func TestRunShutdownRequiresSealedStoreRecords(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err = db.Put(ctx, "run", "unfinished", "workspace", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err == nil || err.Error() != "RUN_SHUTDOWN_UNSEALED" {
		t.Fatal("normal stop inherited an unfinished run", err)
	}
	if err = db.Put(ctx, "run", "unfinished", "workspace", map[string]any{"sealedAt": "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = checkRunShutdown(ctx, db); err == nil {
		t.Fatal("run inventory failure was treated as successful shutdown")
	}
}
