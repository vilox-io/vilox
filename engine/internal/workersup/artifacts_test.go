package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallTargetSetFreezesExactRuntimeAndSurvivesSourceChange(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Supervisor{Store: db}
	root := t.TempDir()
	for name, body := range map[string]string{"simulator.ipa": "simulator bytes", "physical.ipa": "device bytes"} {
		if err = os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config := map[string]any{"run": map[string]any{"install": map[string]any{"when": "once-per-run", "targets": []map[string]any{{"platform": "ios", "runtimeKinds": []string{"simulator"}, "path": "simulator.ipa"}, {"platform": "ios", "runtimeKinds": []string{"physical"}, "path": "physical.ipa"}}}}}
	frozen, err := s.freezeArtifacts(context.Background(), root, config)
	if err != nil {
		t.Fatal(err)
	}
	config["frozenInstallArtifacts"] = frozen
	sim, err := contracts.InstallArtifactFor(config, contracts.Device{Platform: "ios", Kind: "simulator"})
	if err != nil {
		t.Fatal(err)
	}
	physical, err := contracts.InstallArtifactFor(config, contracts.Device{Platform: "ios", Kind: "physical"})
	if err != nil {
		t.Fatal(err)
	}
	if sim["sha256"] == physical["sha256"] {
		t.Fatal("runtime selectors lost")
	}
	if _, err = contracts.InstallArtifactFor(config, contracts.Device{Platform: "ios", Kind: "unknown"}); err == nil {
		t.Fatal("unknown runtime consumed an arbitrary IPA")
	}
	if _, err = contracts.InstallArtifactFor(config, contracts.Device{Platform: "android", Kind: "physical"}); err == nil {
		t.Fatal("declared install silently omitted for unmatched target")
	}
	_ = os.WriteFile(filepath.Join(root, "simulator.ipa"), []byte("changed"), 0600)
	path, err := s.ArtifactPath(sim)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if string(body) != "simulator bytes" {
		t.Fatal("did not use frozen bytes")
	}
	sim["size"] = "0"
	if _, err = s.ArtifactPath(sim); err == nil {
		t.Fatal("mismatched metadata accepted")
	}
}

func TestInstallTargetSetRejectsAmbiguousAndMalformedDeclarations(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Supervisor{Store: db}
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "app.apk"), []byte("apk"), 0600)
	target := map[string]any{"platform": "android", "runtimeKinds": []string{"physical", "simulator"}, "path": "app.apk"}
	for _, install := range []any{"bad", map[string]any{"when": "once-per-run", "android": "app.apk"}, map[string]any{"when": "once-per-run", "targets": []any{target, target}}} {
		if _, err = s.freezeArtifacts(context.Background(), root, map[string]any{"run": map[string]any{"install": install}}); err == nil {
			t.Fatalf("accepted %#v", install)
		}
	}
}
