package providers

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectedXcodeProductGraphExcludesUnreferencedFilesAndDetectsMutation(t *testing.T) {
	for _, mutate := range []bool{false, true} {
		t.Run(map[bool]string{false: "frozen_graph", true: "changed_product"}[mutate], func(t *testing.T) {
			source := t.TempDir()
			runner := filepath.Join(source, "Debug", "Runner.app")
			if e := os.MkdirAll(runner, 0700); e != nil {
				t.Fatal(e)
			}
			executable := filepath.Join(runner, "Runner")
			os.WriteFile(executable, []byte("signed-executable"), 0700)
			descriptor := filepath.Join(source, "test.xctestrun")
			os.WriteFile(descriptor, []byte("selected-descriptor"), 0600)
			os.WriteFile(filepath.Join(source, "unrelated-private-file"), []byte("must-not-copy"), 0600)
			doc := map[string]any{"Target": map[string]any{"TestHostPath": "__TESTROOT__/Debug/Runner.app", "TestBundlePath": "__TESTHOST__/Runner", "DependentProductPaths": []any{"__TESTROOT__/Debug/Runner.app"}}}
			entries, err := TestProductPlan(descriptor, doc)
			if err != nil {
				t.Fatal(err)
			}
			hash, _ := ArtifactHash(descriptor)
			r := contracts.PreparationRecord{PreparationID: "owned-operation", Parameters: map[string]any{"artifact": descriptor, "artifactHash": hash, "productEntries": entries}}
			registry := NewRegistry(privacy.NewMemoryKeys())
			registry.Root = t.TempDir()
			if mutate {
				os.WriteFile(executable, []byte("changed-executable"), 0700)
			}
			frozen, products, err := FreezeTestProducts(registry, r)
			if mutate {
				if err == nil {
					t.Fatal("changed signed product accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(frozen); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(products, "unrelated-private-file")); !os.IsNotExist(err) {
				t.Fatal("copied unrelated file", err)
			}
			os.WriteFile(executable, []byte("draft-changed-after-freeze"), 0700)
			bytes, err := os.ReadFile(filepath.Join(products, "Debug/Runner.app/Runner"))
			if err != nil || string(bytes) != "signed-executable" {
				t.Fatal(string(bytes), err)
			}
		})
	}
}
func TestProductGraphRejectsExternalDependency(t *testing.T) {
	source := t.TempDir()
	descriptor := filepath.Join(source, "test.xctestrun")
	os.WriteFile(descriptor, []byte("descriptor"), 0600)
	if _, err := TestProductPlan(descriptor, map[string]any{"TestHostPath": filepath.Join(t.TempDir(), "outside.app")}); err == nil {
		t.Fatal("external signed product silently included")
	}
}
