package runtimecontrol

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/payload"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func installFixture(t *testing.T, directory, build string) {
	t.Helper()
	files := map[string]payload.Entry{}
	for _, relative := range []string{"bin/vilox-engine", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json", "web/index.html", "optional/unused.txt"} {
		full := filepath.Join(directory, relative)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		body := []byte(relative + build)
		if err := os.WriteFile(full, body, 0700); err != nil {
			t.Fatal(err)
		}
		files[relative] = payload.Entry{Size: int64(len(body))}
	}
	manifest := payload.Manifest{Version: "0.0.2", ProtocolVersion: contracts.ProtocolVersion, BuildID: build, Files: files}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledRuntimeSurvivesSourceRemovalWithoutStartingEngine(t *testing.T) {
	source := filepath.Join(t.TempDir(), "downloaded-plugin")
	installFixture(t, source, "portable")
	paths := Paths{Root: filepath.Join(t.TempDir(), "registry")}
	installed, err := paths.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	manifest, err := payload.Load(installed.Manifest)
	if err != nil || manifest.BuildID != installed.BuildID || manifest.InstallationID != installed.InstallationID {
		t.Fatal("installation depended on source", installed, manifest, err)
	}
	var instance Instance
	if err := paths.Read("instance", &instance); !os.IsNotExist(err) {
		t.Fatal("installation started engine", instance, err)
	}
}

func TestConcurrentEntryInstallationsPublishOneRuntime(t *testing.T) {
	source := t.TempDir()
	installFixture(t, source, "shared")
	paths := Paths{Root: filepath.Join(t.TempDir(), "registry")}
	var workers sync.WaitGroup
	results := make(chan Installed, 8)
	for i := 0; i < cap(results); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			installed, err := paths.Install(context.Background(), source)
			if err != nil {
				t.Error(err)
				return
			}
			results <- installed
		}()
	}
	workers.Wait()
	close(results)
	var active Installed
	if err := paths.Read("active", &active); err != nil {
		t.Fatal(err)
	}
	for result := range results {
		if result != active {
			t.Fatal("different installations selected", result, active)
		}
	}
	versions, err := os.ReadDir(filepath.Join(paths.Root, "versions"))
	if err != nil || len(versions) != 1 {
		t.Fatal("duplicate installation or staging", versions, err)
	}
}

func TestRuntimeReuseChecksLaunchPathsWithoutScanningOtherPayloadContents(t *testing.T) {
	source := t.TempDir()
	installFixture(t, source, "first")
	paths := Paths{Root: filepath.Join(t.TempDir(), "registry")}
	installed, err := paths.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	optional := filepath.Join(filepath.Dir(installed.Manifest), "optional/unused.txt")
	if err := os.Remove(optional); err != nil {
		t.Fatal(err)
	}
	same, err := paths.Install(context.Background(), source)
	if err != nil || same != installed {
		t.Fatal("reuse enumerated all payload contents", same, err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(installed.Manifest), "worker/dist/runner.js")); err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Install(context.Background(), source); err == nil {
		t.Fatal("missing launch file silently accepted")
	}
}

func TestRuntimeInstallUsesVersionedIdentityAndNeverReplacesRunningPayload(t *testing.T) {
	source := t.TempDir()
	installFixture(t, source, "first")
	paths := Paths{Root: filepath.Join(t.TempDir(), "registry")}
	installed, err := paths.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if installed.InstallationID == "" || !strings.HasPrefix(installed.Manifest, filepath.Join(paths.Root, "versions")+string(filepath.Separator)) {
		t.Fatal(installed)
	}
	lock, err := paths.Lock(context.Background(), "engine", false)
	if err != nil {
		t.Fatal(err)
	}
	same, err := paths.Install(context.Background(), source)
	if err != nil || same != installed {
		t.Fatal(same, err)
	}
	installFixture(t, source, "second")
	if _, err := paths.Install(context.Background(), source); err == nil || err.Error() != "RUNTIME_UPDATE_REQUIRES_STOP" {
		t.Fatal(err)
	}
	var active Installed
	if err := paths.Read("active", &active); err != nil || active != installed {
		t.Fatal(active, err)
	}
	lock.Close()
	if err := paths.Write("instance", Instance{Phase: "interrupted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Install(context.Background(), source); err == nil || err.Error() != "RUNTIME_UPDATE_REQUIRES_STOP" {
		t.Fatal("unconfirmed engine replaced", err)
	}
	if err := paths.Write("instance", Instance{Phase: "stopped"}); err != nil {
		t.Fatal(err)
	}
	next, err := paths.Install(context.Background(), source)
	if err != nil || next.Manifest == installed.Manifest || next.InstallationID == installed.InstallationID || next.BuildID != "second" {
		t.Fatal(next, err)
	}
	body, err := os.ReadFile(filepath.Join(filepath.Dir(installed.Manifest), "bin/vilox-engine"))
	if err != nil || string(body) != "bin/vilox-enginefirst" {
		t.Fatal("old runtime changed", string(body), err)
	}
}

func TestFailedCopyDoesNotActivatePartialRuntime(t *testing.T) {
	source := t.TempDir()
	installFixture(t, source, "first")
	paths := Paths{Root: filepath.Join(t.TempDir(), "registry")}
	installed, err := paths.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	installFixture(t, source, "second")
	if err := os.WriteFile(filepath.Join(source, "optional/unused.txt"), []byte("changed length"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Install(context.Background(), source); err == nil {
		t.Fatal("partial copy activated")
	}
	var active Installed
	if err := paths.Read("active", &active); err != nil || active != installed {
		t.Fatal("failed copy changed active runtime", active, err)
	}
	versions, err := os.ReadDir(filepath.Join(paths.Root, "versions"))
	if err != nil || len(versions) != 1 {
		t.Fatal("failed copy retained staging", versions, err)
	}
}
