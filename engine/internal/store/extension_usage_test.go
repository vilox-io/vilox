package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestExtensionPackageUsesExactVersionAndEveryUnclosedResourceAcrossWorkspaces(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "explicit #root?"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, fixture := range []struct{ kind, id, workspace, plugin, version, status string }{
		{"closure", "pending", "one", "sample", "1.0.0", "pending"},
		{"closure", "unknown", "two", "sample", "1.0.0", "unresolved"},
		{"closure", "missing-status", "two", "sample", "1.0.0", ""},
		{"closure", "closed", "one", "sample", "1.0.0", "closed"},
		{"closure", "closed-unproven", "one", "sample", "1.0.0", "closed"},
		{"closure", "other-version", "one", "sample", "2.0.0", "pending"},
		{"closure", "other-plugin", "one", "foreign", "1.0.0", "pending"},
		{"not-a-closure", "nonresource", "one", "sample", "1.0.0", "pending"},
	} {
		value := contracts.ResourceClosure{ResourceID: fixture.id, Kind: "app_sdk_session", Status: fixture.status, Metadata: map[string]any{"pluginId": fixture.plugin, "pluginVersion": fixture.version}}
		if fixture.id == "closed" {
			value.ProofRef = "owner-retirement-proof"
		}
		if err := s.Put(t.Context(), fixture.kind, fixture.id, fixture.workspace, value); err != nil {
			t.Fatal(err)
		}
	}
	uses, err := ExtensionPackageUses(t.Context(), s.Root, "sample", "1.0.0")
	want := []ExtensionPackageUse{{"one", "closed-unproven", "app_sdk_session", "closed"}, {"one", "pending", "app_sdk_session", "pending"}, {"two", "missing-status", "app_sdk_session", ""}, {"two", "unknown", "app_sdk_session", "unresolved"}}
	if err != nil || !reflect.DeepEqual(uses, want) {
		t.Fatal("version/root/resource isolation failed", uses, err)
	}
	other, err := ExtensionPackageUses(t.Context(), s.Root, "sample", "2.0.0")
	if err != nil || len(other) != 1 || other[0].ResourceID != "other-version" {
		t.Fatal(other, err)
	}
	// The read observes committed WAL content without checkpointing or changing
	// DB modes, even when the database and its directory cannot be written.
	before := map[string][]byte{}
	for _, name := range []string{"state.sqlite", "state.sqlite-wal", "state.sqlite-shm"} {
		body, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = body
		if err := os.Chmod(filepath.Join(s.Root, name), 0400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(filepath.Join(s.Root, name), 0600) })
	}
	if err := os.Chmod(s.Root, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(s.Root, 0700) })
	uses, err = ExtensionPackageUses(t.Context(), s.Root, "sample", "1.0.0")
	if err != nil || !reflect.DeepEqual(uses, want) {
		t.Fatal("read-only state did not retain live package uses", uses, err)
	}
	if info, err := os.Stat(s.Root); err != nil || info.Mode().Perm() != 0500 {
		t.Fatal("usage probe changed root permissions", info, err)
	}
	for name, body := range before {
		after, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil || !bytes.Equal(body, after) {
			t.Fatal("usage query wrote state", name, err)
		}
		if info, err := os.Stat(filepath.Join(s.Root, name)); err != nil || info.Mode().Perm() != 0400 {
			t.Fatal("usage probe changed file permissions", name, info, err)
		}
	}
	// Restore permissions before the writer's deferred close/checkpoint.
	os.Chmod(s.Root, 0700)
	for name := range before {
		os.Chmod(filepath.Join(s.Root, name), 0600)
	}
}

func TestExtensionPackageUsesFreshRootDoesNotCreateState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pure-cli-root")
	uses, err := ExtensionPackageUses(t.Context(), root, "sample", "1.0.0")
	if err != nil || len(uses) != 0 {
		t.Fatal(uses, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("read-only probe created its root", err)
	}
}

func TestExtensionPackageUsesPreservesRealDatabaseAndSchemaErrors(t *testing.T) {
	for _, fixture := range []struct{ name, schema, expected string }{
		{"no-format", "CREATE TABLE unrelated(id)", "no such table: state_format"},
		{"wrong-format", "CREATE TABLE state_format(id,format); INSERT INTO state_format VALUES(1,'other')", ErrUnsupportedStateFormat.Error()},
		{"no-docs", "CREATE TABLE state_format(id,format); INSERT INTO state_format VALUES(1,'" + StateFormat + "')", "no such table: docs"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "state.sqlite")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(fixture.schema); err != nil {
				t.Fatal(err)
			}
			db.Close()
			before, _ := os.ReadFile(path)
			if _, err := ExtensionPackageUses(t.Context(), root, "sample", "1.0.0"); err == nil || !strings.Contains(err.Error(), fixture.expected) {
				t.Fatal("schema error was converted to unused", err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("schema failure migrated the database")
			}
		})
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "state.sqlite"), []byte("not a database"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtensionPackageUses(t.Context(), root, "sample", "1.0.0"); err == nil {
		t.Fatal("database IO/format error was swallowed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ExtensionPackageUses(ctx, root, "sample", "1.0.0"); !errors.Is(err, context.Canceled) {
		t.Fatal("query lost caller cancellation", err)
	}
}
