// Package testworker builds isolated collection/attempt protocol fixtures. It
// does not substitute a device or provide native acceptance evidence.
package testworker

import (
	"os"
	"path/filepath"
	"testing"
)

// Write creates a dependency-free ESM package for collection/attempt tests.
func Write(t testing.TB, sdk, bootstrap string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"package.json":   `{"name":"@vilox/test","version":"0.1.0","type":"module","dependencies":{}}`,
		"dist/index.js":  sdk,
		"dist/runner.js": bootstrap,
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "dist/runner.js")
}
