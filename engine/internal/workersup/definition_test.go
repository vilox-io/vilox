package workersup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/store"
)

func TestDefinitionOwnershipIsPartOfFrozenIdentity(t *testing.T) {
	one := DefinitionIdentity("one", "same-source", nil)
	two := DefinitionIdentity("two", "same-source", nil)
	if one == two || one != DefinitionIdentity("one", "same-source", nil) {
		t.Fatal("definition identity lost workspace ownership or determinism")
	}
}

func TestRecollectionReusesReadOnlySnapshotAndRejectsChangedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	original := []byte(`{"source":"frozen"}`)
	if err := publishSnapshot(path, original); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = publishSnapshot(path, original); err != nil {
		t.Fatal("identical recollection tried to overwrite read-only data", err)
	}
	if err = publishSnapshot(path, []byte(`{"source":"changed"}`)); err == nil {
		t.Fatal("frozen bytes were replaced")
	}
	after, err := os.Stat(path)
	if err != nil || after.Mode().Perm() != 0400 || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal(after, err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != string(original) {
		t.Fatal("immutable snapshot changed", err)
	}
}

func TestActualCollectedDefinitionsRetainTheirWorkspaceAtCreation(t *testing.T) {
	sameDefinition := func(first, second Definition) bool {
		t.Helper()
		left, err := json.Marshal(first)
		if err != nil {
			t.Fatal(err)
		}
		right, err := json.Marshal(second)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Equal(left, right)
	}
	s, first, root := persistentFixture(t, func(string) string {
		return `import {test} from '@vilox/test';test('workspace identity',{requires:{}},async()=>{});`
	})
	ctx := context.Background()
	var retained Definition
	revision, err := s.Store.GetInWorkspace(ctx, "definition", first.DefinitionHash, "w", &retained)
	if err != nil || !sameDefinition(first, retained) {
		t.Fatal("collected definition was not created in its owning workspace", retained, err)
	}
	for _, wrongWorkspace := range []string{"other", ""} {
		if _, err = s.Store.GetInWorkspace(ctx, "definition", first.DefinitionHash, wrongWorkspace, &retained); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("definition escaped its workspace", wrongWorkspace, err)
		}
	}
	second, err := s.Collect(ctx, "other", root, []string{"case.vilox.ts"}, map[string]any{})
	if err != nil || second.DefinitionHash == first.DefinitionHash || second.SnapshotHash != first.SnapshotHash {
		t.Fatal("identical source lost workspace-specific definition identity", first, second, err)
	}
	if _, err = s.Store.GetInWorkspace(ctx, "definition", second.DefinitionHash, "other", &retained); err != nil || !sameDefinition(second, retained) {
		t.Fatal("second workspace cannot retrieve its collected definition", retained, err)
	}
	if _, err = s.Store.GetInWorkspace(ctx, "definition", second.DefinitionHash, "w", &retained); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("second workspace's definition was visible from the first", err)
	}
	again, err := s.Collect(ctx, "w", root, []string{"case.vilox.ts"}, map[string]any{})
	if err != nil || !sameDefinition(first, again) {
		t.Fatal("recollection replaced the immutable definition", first, again, err)
	}
	if next, err := s.Store.GetInWorkspace(ctx, "definition", first.DefinitionHash, "w", &retained); err != nil || next != revision || !sameDefinition(first, retained) {
		t.Fatal("recollection changed stored content or revision", revision, next, retained, err)
	}
}
