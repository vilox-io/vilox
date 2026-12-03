package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestEnsureDefaultWorkspaceCreatesOnlyOneLocalWorkspace(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := filepath.Join(t.TempDir(), "state")
	open := func() *store.Store {
		t.Helper()
		db, err := store.Open(state)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	t.Cleanup(func() { _ = db.Close() })

	workspaces := func() []contracts.Workspace {
		t.Helper()
		rows, err := db.List(ctx, "workspace", "")
		if err != nil {
			t.Fatal(err)
		}
		out := make([]contracts.Workspace, 0, len(rows))
		for _, raw := range rows {
			var workspace contracts.Workspace
			if err := contracts.DecodeJSON(raw, &workspace); err != nil {
				t.Fatal(err)
			}
			out = append(out, workspace)
		}
		return out
	}

	if err := EnsureDefaultWorkspace(ctx, db); err != nil {
		t.Fatal(err)
	}
	first := workspaces()
	if len(first) != 1 {
		t.Fatalf("workspaces = %d, want 1", len(first))
	}
	root, err := filepath.EvalSymlinks(filepath.Join(home, ".vilox", "local"))
	if err != nil {
		t.Fatal(err)
	}
	if first[0].Name != defaultWorkspaceName || first[0].Root != root {
		t.Fatalf("default workspace = %#v", first[0])
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("default workspace root = %v, stat error = %v", info, err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	if err := EnsureDefaultWorkspace(ctx, db); err != nil {
		t.Fatal(err)
	}
	second := workspaces()
	if len(second) != 1 {
		t.Fatalf("workspaces after restart = %d, want 1", len(second))
	}
	if second[0].WorkspaceID != first[0].WorkspaceID {
		t.Fatalf("workspace id after restart = %q, want %q", second[0].WorkspaceID, first[0].WorkspaceID)
	}
}
