package payload

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func payloadFixture(t *testing.T) (string, Manifest) {
	t.Helper()
	root := t.TempDir()
	manifest := Manifest{Version: "0.1.0", ProtocolVersion: contracts.ProtocolVersion, BuildID: "build-current", Files: map[string]Entry{}}
	for _, name := range []string{"bin/vilox-engine", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json"} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(name), 0700); err != nil {
			t.Fatal(err)
		}
		manifest.Files[name] = Entry{Size: int64(len(name))}
	}
	return filepath.Join(root, "manifest.json"), manifest
}
func writePayloadFixture(t *testing.T, path string, manifest Manifest) {
	t.Helper()
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadChecksLaunchPathsAndProtocolWithoutReadingPayloadFiles(t *testing.T) {
	path, manifest := payloadFixture(t)
	// Non-launch contents are used only when their owning operation opens them.
	manifest.Files["optional/not-installed-yet"] = Entry{Size: 1024}
	writePayloadFixture(t, path, manifest)
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "node/bin/node"), []byte("new contents without a digest contract"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal("manifest open read full payload bytes", err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path), "worker/dist/runner.js")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("missing launch path accepted")
	}
}

func TestLoadRejectsInvalidVersionBuildProtocolAndEscapingEntries(t *testing.T) {
	for _, mode := range []string{"version", "build", "protocol", "entry", "executable"} {
		t.Run(mode, func(t *testing.T) {
			path, manifest := payloadFixture(t)
			switch mode {
			case "version":
				manifest.Version = "../bad"
			case "build":
				manifest.BuildID = ""
			case "protocol":
				manifest.ProtocolVersion = "different"
			case "entry":
				manifest.Files["../outside"] = Entry{}
			case "executable":
				if err := os.Chmod(filepath.Join(filepath.Dir(path), "node/bin/node"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			writePayloadFixture(t, path, manifest)
			if _, err := Load(path); err == nil {
				t.Fatal("invalid packaged runtime accepted", mode)
			}
		})
	}
}
