package workersup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefinitionOwnershipIsPartOfFrozenIdentity(t *testing.T) {
	runtime := RuntimeIdentity{NodeVersion: "v24", SDKHash: "sdk", BootstrapHash: "worker", ProtocolVersion: "1"}
	one := DefinitionIdentity("one", "same-source", runtime, nil)
	two := DefinitionIdentity("two", "same-source", runtime, nil)
	if one == two || one != DefinitionIdentity("one", "same-source", runtime, nil) {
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
