package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func preparationProductFixture(t *testing.T) (string, contracts.PreparationRecord, *Provider) {
	t.Helper()
	root := t.TempDir()
	for path, contents := range map[string]string{
		"Runner.app/Runner":                             "runner-v1",
		"Runner.app/PlugIns/Execution.xctest/Execution": "executor-v1",
		"Mobile.app/Mobile":                             "mobile-v1",
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	document := map[string]any{"Tests": []any{map[string]any{
		"TestHostPath":    "__TESTROOT__/Runner.app",
		"TestBundlePath":  "__TESTHOST__/PlugIns/Execution.xctest",
		"UITargetAppPath": "__TESTROOT__/Mobile.app",
	}}}
	descriptor := filepath.Join(root, "Execution.xctestrun")
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(descriptor, raw, 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := providers.TestProductPlan(descriptor, document)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := providers.ArtifactHash(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	record := contracts.PreparationRecord{Parameters: map[string]any{"artifact": descriptor, "artifactHash": hash, "productEntries": entries}}
	// Exercise the same JSON representation that the durable store returns.
	raw, err = json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &record); err != nil {
		t.Fatal("preparation JSON roundtrip", err)
	}
	tool := filepath.Join(t.TempDir(), "plist-fixture")
	if err = os.WriteFile(tool, []byte("#!/bin/sh\n[ \"$#\" = 5 ] && [ \"$1\" = -convert ] && [ \"$2\" = json ] && [ \"$3\" = -o ] && [ \"$4\" = - ] || exit 97\nexec /bin/cat \"$5\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := New("unused-device-tool", nil)
	p.plistTool = tool
	return descriptor, record, p
}

func TestPreparationReuseComparesReferencedProductsWithAnUnchangedDescriptor(t *testing.T) {
	for _, mutation := range []string{"unchanged", "executor", "add-resource", "remove-resource", "relocate"} {
		t.Run(mutation, func(t *testing.T) {
			descriptor, record, p := preparationProductFixture(t)
			original, err := os.ReadFile(descriptor)
			if err != nil {
				t.Fatal(err)
			}
			executor := filepath.Join(filepath.Dir(descriptor), "Runner.app/PlugIns/Execution.xctest/Execution")
			switch mutation {
			case "executor":
				err = os.WriteFile(executor, []byte("executor-v2"), 0700)
			case "add-resource":
				err = os.WriteFile(filepath.Join(filepath.Dir(executor), "new-resource"), []byte("new"), 0600)
			case "remove-resource":
				err = os.Remove(executor)
			case "relocate":
				root := t.TempDir()
				err = os.CopyFS(root, os.DirFS(filepath.Dir(descriptor)))
				descriptor = filepath.Join(root, filepath.Base(descriptor))
			}
			if err != nil {
				t.Fatal(err)
			}
			actual, err := os.ReadFile(descriptor)
			if err != nil || string(actual) != string(original) {
				t.Fatal("fixture changed the descriptor instead of its referenced products", err)
			}
			requested := providers.Preparation{Artifact: descriptor}
			if match, err := p.PlatformProvider.PreparationArtifactsMatch(context.Background(), record, requested); err != nil || !match {
				t.Fatal("single-file identity should reproduce the original incorrect reuse", match, err)
			}
			match, err := p.PreparationArtifactsMatch(context.Background(), record, requested)
			want := mutation == "unchanged" || mutation == "relocate"
			if err != nil || match != want {
				t.Fatal("product graph identity", match, want, err)
			}
		})
	}
}

func TestPreparationReuseWithoutASuppliedBuildDoesNotReadProductFiles(t *testing.T) {
	p := New("unused-device-tool", nil)
	p.plistTool = "must-not-run-a-plist-process"
	match, err := p.PreparationArtifactsMatch(context.Background(), contracts.PreparationRecord{}, providers.Preparation{})
	if err != nil || !match {
		t.Fatal("healthy owned source must be reusable without reopening a build", match, err)
	}
}

func TestPreparationReuseCannotHideUnreadableReferencedProducts(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "same-descriptor", true: "changed-descriptor"}[changed], func(t *testing.T) {
			descriptor, record, p := preparationProductFixture(t)
			if changed {
				raw, err := os.ReadFile(descriptor)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(descriptor, append(raw, '\n'), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(filepath.Join(filepath.Dir(descriptor), "Mobile.app")); err != nil {
				t.Fatal(err)
			}
			if match, err := p.PreparationArtifactsMatch(context.Background(), record, providers.Preparation{Artifact: descriptor}); err == nil || match {
				t.Fatal("missing referenced product must report its preflight failure", match, err)
			}
		})
	}
}
