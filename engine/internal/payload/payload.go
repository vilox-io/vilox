// Package payload describes a packaged runtime and checks the paths required to
// launch it. Opening a manifest never reads or hashes its payload files.
package payload

import (
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox/engine/contracts"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

type Entry struct {
	Size int64 `json:"size"`
}
type Manifest struct {
	Version         string           `json:"version"`
	ProtocolVersion string           `json:"protocolVersion"`
	BuildID         string           `json:"buildId"`
	InstallationID  string           `json:"installationId,omitempty"`
	Missing         []string         `json:"missing"`
	Files           map[string]Entry `json:"files"`
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
var idPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,127}$`)

func Load(path string) (Manifest, error) {
	var manifest Manifest
	file, err := os.Open(path)
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return manifest, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return manifest, errors.New("PAYLOAD_MANIFEST_BUDGET")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil {
		return manifest, err
	}
	if len(raw) > 8<<20 {
		return manifest, errors.New("PAYLOAD_MANIFEST_BUDGET")
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.ProtocolVersion != contracts.ProtocolVersion || !versionPattern.MatchString(manifest.Version) || !idPattern.MatchString(manifest.BuildID) || manifest.InstallationID != "" && !idPattern.MatchString(manifest.InstallationID) || len(manifest.Files) == 0 || len(manifest.Files) > 25000 || len(manifest.Missing) != 0 {
		return manifest, errors.New("PAYLOAD_MANIFEST_INVALID")
	}
	for relative, entry := range manifest.Files {
		if filepath.IsAbs(relative) || filepath.Clean(relative) != relative || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || entry.Size < 0 || entry.Size > 1<<30 {
			return manifest, errors.New("PAYLOAD_ENTRY_INVALID")
		}
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return manifest, err
	}
	requiredFiles := []string{"bin/vilox-engine", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "worker/dist/outline.js", "worker/dist/lab-config.js", "native/vilox-device.apk", "native/scrcpy-server", "web/index.html", "compliance/NOTICE.txt", "compliance/sbom.json"}
	if runtime.GOOS == "darwin" {
		if _, present := manifest.Files["bin/vilox-ios-preview"]; present {
			requiredFiles = append(requiredFiles, "bin/vilox-ios-preview")
		}
		requiredFiles = append(requiredFiles, "bin/vilox-ios-webinspector",
			"native/harmony/entry-default-unsigned.hap", "native/harmony/entry-ohosTest-unsigned.hap",
			"native/ios-simulator/vilox-simulator.xctestrun")
	}
	for _, required := range requiredFiles {
		if _, ok := manifest.Files[required]; !ok {
			return manifest, errors.New("PAYLOAD_REQUIRED_FILE_MISSING")
		}
		full, err := filepath.EvalSymlinks(filepath.Join(root, required))
		if err != nil {
			return manifest, err
		}
		within, err := filepath.Rel(root, full)
		if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
			return manifest, errors.New("PAYLOAD_PATH_ESCAPES_BUNDLE")
		}
		info, err := os.Stat(full)
		if err != nil {
			return manifest, err
		}
		if !info.Mode().IsRegular() {
			return manifest, errors.New("PAYLOAD_FILE_TYPE_INVALID")
		}
		if (required == "bin/vilox-engine" || required == "bin/vilox" || required == "node/bin/node" || required == "bin/vilox-ios-webinspector" || required == "bin/vilox-ios-preview") && info.Mode()&0111 == 0 {
			return manifest, errors.New("PAYLOAD_EXECUTABLE_REQUIRED")
		}
	}
	return manifest, nil
}
