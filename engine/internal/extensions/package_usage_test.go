package extensions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestRemoveChecksDurableUnclosedResourcesForEveryInstalledVersion(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := Manager{Root: s.Root}
	source := testPackage(t, "testing", "sample-tests", "")
	old, err := m.Install(t.Context(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest := old.Manifest
	manifest.Version = "0.2.0"
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	current, err := m.Install(t.Context(), source, nil)
	if err != nil {
		t.Fatal(err)
	}
	closure := contracts.ResourceClosure{ResourceID: "orphan-sdk", Kind: "app_sdk_session", Status: "unresolved", Metadata: map[string]any{"pluginId": old.ID, "pluginVersion": old.Version}}
	if err := s.Put(t.Context(), "closure", closure.ResourceID, "w", closure); err != nil {
		t.Fatal(err)
	}
	registry, _ := os.ReadFile(filepath.Join(s.Root, "plugins", "installed.json"))
	oldBytes, _ := os.ReadFile(filepath.Join(old.Directory, "case.vilox.ts"))
	currentBytes, _ := os.ReadFile(filepath.Join(current.Directory, "case.vilox.ts"))
	if err := m.Remove(old.ID); err == nil || err.Error() != "PLUGIN_BUSY" {
		t.Fatal("an orphan using an inactive installed version lost its package", err)
	}
	for path, before := range map[string][]byte{filepath.Join(s.Root, "plugins", "installed.json"): registry, filepath.Join(old.Directory, "case.vilox.ts"): oldBytes, filepath.Join(current.Directory, "case.vilox.ts"): currentBytes} {
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatal("busy removal changed immutable package/registry bytes", path, err)
		}
	}
	closure.Metadata["pluginVersion"] = current.Version
	if err := s.Put(t.Context(), "closure", closure.ResourceID, "w", closure); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(old.ID); err == nil || err.Error() != "PLUGIN_BUSY" {
		t.Fatal("active version orphan lost its package", err)
	}
	for _, directory := range []string{old.Directory, current.Directory} {
		if _, err := os.Stat(filepath.Join(directory, ".lease")); !os.IsNotExist(err) {
			t.Fatal("busy durable-reference removal touched package lease files", err)
		}
	}
	closure.Status = "closed"
	closure.ProofRef = "actual-owner-retired"
	if err := s.Put(t.Context(), "closure", closure.ResourceID, "w", closure); err != nil {
		t.Fatal(err)
	}
	for _, other := range []struct{ id, version string }{{old.ID, "9.0.0"}, {"foreign-plugin", current.Version}} {
		closure.ResourceID, closure.Status = other.id+other.version, "unresolved"
		closure.Metadata = map[string]any{"pluginId": other.id, "pluginVersion": other.version}
		if err := s.Put(t.Context(), "closure", closure.ResourceID, "other-workspace", closure); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Remove(old.ID); err != nil {
		t.Fatal("closed/noninstalled-version/foreign-plugin references blocked removal", err)
	}
}

func TestRemoveWithoutStateStaysPureCLIAndDatabaseFailuresFailClosed(t *testing.T) {
	for _, hasBadState := range []bool{false, true} {
		m := Manager{Root: t.TempDir()}
		p, err := m.Install(t.Context(), testPackage(t, "testing", "sample-tests", ""), nil)
		if err != nil {
			t.Fatal(err)
		}
		if hasBadState {
			if err := os.WriteFile(filepath.Join(m.Root, "state.sqlite"), []byte("not a database"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err = m.Remove(p.ID)
		if hasBadState {
			if err == nil || strings.Contains(err.Error(), "PLUGIN_BUSY") {
				t.Fatal("database error was hidden", err)
			}
			if _, err := os.Stat(p.Directory); err != nil {
				t.Fatal("failed database probe removed the package", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(m.Root, "state.sqlite")); !os.IsNotExist(err) {
				t.Fatal("pure CLI removal created an Engine database", err)
			}
		}
	}
}
