// Package payload validates the exact packaged runtime before host credentials or device connections are opened.
package payload

import (
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Entry struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type Manifest struct {
	ProtocolVersion string           `json:"protocolVersion"`
	Missing         []string         `json:"missing"`
	Files           map[string]Entry `json:"files"`
}

func Verify(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(raw) > 8<<20 {
		return errors.New("PAYLOAD_MANIFEST_BUDGET")
	}
	var manifest Manifest
	if json.Unmarshal(raw, &manifest) != nil || manifest.ProtocolVersion != contracts.ProtocolVersion || len(manifest.Files) == 0 || len(manifest.Files) > 25000 || len(manifest.Missing) != 0 {
		return errors.New("PAYLOAD_MANIFEST_INVALID")
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	for _, required := range []string{"bin/viloxd", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "worker/dist/runtime.json", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json"} {
		if _, ok := manifest.Files[required]; !ok {
			return errors.New("PAYLOAD_REQUIRED_FILE_MISSING")
		}
	}
	for relative, entry := range manifest.Files {
		if filepath.IsAbs(relative) || filepath.Clean(relative) != relative || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || entry.Size < 0 || entry.Size > 1<<30 {
			return errors.New("PAYLOAD_ENTRY_INVALID")
		}
		full, err := filepath.EvalSymlinks(filepath.Join(root, relative))
		if err != nil {
			return err
		}
		within, err := filepath.Rel(root, full)
		if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
			return errors.New("PAYLOAD_PATH_ESCAPES_BUNDLE")
		}
		file, err := os.Open(full)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Size {
			file.Close()
			return errors.New("PAYLOAD_SIZE_OR_TYPE_MISMATCH")
		}
		hash := sha256.New()
		size, err := io.Copy(hash, io.LimitReader(file, entry.Size+1))
		file.Close()
		if err != nil || size != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return errors.New("PAYLOAD_HASH_MISMATCH")
		}
	}
	return nil
}
