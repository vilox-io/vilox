// Package testworker builds isolated collection/attempt protocol fixtures. It
// does not substitute a device or provide native acceptance evidence.
package testworker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type runtimeFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func filesHash(files []runtimeFile) string {
	var data strings.Builder
	data.WriteString("vilox-runtime-files-v1\n")
	for _, file := range files {
		fmt.Fprintf(&data, "%s\x00%d\x00%s\n", file.Path, file.Size, file.SHA256)
	}
	return hash([]byte(data.String()))
}

// Write creates a dependency-free ESM package using the current canonical
// manifest format, so production Identity checks remain enabled in tests.
// A collection script can read ./runtime.json for its complete SDK hash.
func Write(t testing.TB, sdk, bootstrap string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	contents := map[string][]byte{
		"package.json":   []byte(`{"name":"@vilox/wright","version":"0.0.1","type":"module","dependencies":{}}`),
		"dist/index.js":  []byte(sdk),
		"dist/runner.js": []byte(bootstrap),
	}
	var sdkFiles, bootstrapFiles []runtimeFile
	for name, raw := range contents {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), raw, 0600); err != nil {
			t.Fatal(err)
		}
		file := runtimeFile{Path: name, Size: int64(len(raw)), SHA256: hash(raw)}
		bootstrapFiles = append(bootstrapFiles, file)
		if name != "dist/runner.js" {
			sdkFiles = append(sdkFiles, file)
		}
	}
	sort.Slice(sdkFiles, func(i, j int) bool { return sdkFiles[i].Path < sdkFiles[j].Path })
	sort.Slice(bootstrapFiles, func(i, j int) bool { return bootstrapFiles[i].Path < bootstrapFiles[j].Path })
	manifest, err := json.Marshal(map[string]any{
		"format": "vilox-runtime-v1", "version": "0.0.1", "protocolVersion": "1.0.0",
		"sdkHash": filesHash(sdkFiles), "bootstrapFilesHash": filesHash(bootstrapFiles),
		"sdkFiles": sdkFiles, "bootstrapFiles": bootstrapFiles,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "dist/runtime.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "dist/runner.js")
}
