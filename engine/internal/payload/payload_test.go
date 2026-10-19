package payload

import (
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBundledRuntimeRejectsTamperAndEscapingManifestEntries(t *testing.T) {
	root := t.TempDir()
	m := Manifest{ProtocolVersion: contracts.ProtocolVersion, Files: map[string]Entry{}}
	for _, name := range []string{"bin/viloxd", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "worker/dist/runtime.json", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json"} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		data := []byte(name)
		hash := sha256.Sum256(data)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		m.Files[name] = Entry{SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}
	}
	manifest := filepath.Join(root, "manifest.json")
	write := func() {
		raw, _ := json.Marshal(m)
		if err := os.WriteFile(manifest, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if err := Verify(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node/bin/node"), []byte("wrong runtime"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(manifest); err == nil {
		t.Fatal("tampered runtime accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "node/bin/node"), []byte("node/bin/node"), 0600); err != nil {
		t.Fatal(err)
	}
	m.Files["../outside"] = Entry{Size: 0}
	write()
	if err := Verify(manifest); err == nil {
		t.Fatal("manifest escaped its bundle")
	}
}
