package runtimecontrol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"

	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

const simulatorCaptureRelative = "native/ios-simulator-capture"
const simulatorCaptureReceipt = "native/ios-simulator-capture.json"

type captureFile struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type capturePayload struct {
	Format        string                 `json:"format"`
	Path          string                 `json:"path"`
	InstallPath   string                 `json:"installPath"`
	HostBundleID  string                 `json:"hostBundleID"`
	BuildIdentity string                 `json:"buildIdentity"`
	Sources       map[string]string      `json:"sourceSHA256"`
	Files         map[string]captureFile `json:"files"`
	Signed        bool                   `json:"signedWithProvisioningProfiles"`
	Activated     bool                   `json:"activated"`
	Verified      bool                   `json:"captureVerified"`
}

// The product installer owns the one App. Runtime installation only validates
// its component and observes host readiness; it never installs a second App.
// Missing host/profile is optional for Engine/CLI, mandatory for iOS capture.
func (p Paths) installSimulatorCapture(ctx context.Context, base, installationID string) error {
	manifest, err := payload.Load(filepath.Join(base, "manifest.json"))
	if err != nil {
		return err
	}
	if _, ok := manifest.Files[simulatorCaptureReceipt]; !ok {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_RECEIPT_MISSING")
	}
	var candidate capturePayload
	if err = readCaptureJSON(filepath.Join(base, simulatorCaptureReceipt), &candidate); err != nil {
		return err
	}
	if candidate.Format != "vilox-ios-simulator-capture-payload/v2" || candidate.Path != simulatorCaptureRelative || candidate.InstallPath != iossimcapture.ManagedApplication || candidate.HostBundleID != iossimcapture.HostID || candidate.Activated || candidate.Verified || len(candidate.Files) == 0 || candidate.BuildIdentity != iossimcapture.SourceIdentity() {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_INVALID")
	}
	files, err := captureFiles(filepath.Join(base, candidate.Path))
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(files, candidate.Files) {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_FILES_CHANGED")
	}
	for relative, entry := range candidate.Files {
		declared, ok := manifest.Files[candidate.Path+"/"+relative]
		if !ok || declared.Size != entry.Size {
			return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_INVENTORY_INVALID")
		}
	}
	var host struct {
		BuildIdentity string `json:"buildIdentity"`
		Signed        bool   `json:"hostSignedWithProvisioningProfile"`
	}
	err = readCaptureJSON(filepath.Join(candidate.InstallPath, iossimcapture.HostReceipt), &host)
	if os.IsNotExist(err) {
		return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_HOST_INSTALLATION_REQUIRED", candidate.BuildIdentity, "absent", candidate.InstallPath)
	}
	if err != nil {
		return err
	}
	if !host.Signed {
		return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_HOST_PROFILE_REQUIRED", candidate.BuildIdentity, host.BuildIdentity, candidate.InstallPath)
	}
	if host.BuildIdentity != candidate.BuildIdentity {
		return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_HOST_BUILD_MISMATCH", candidate.BuildIdentity, host.BuildIdentity, candidate.InstallPath)
	}
	component, err := iossimcapture.Resolve(ctx)
	if err != nil {
		return err
	}
	if component.App != candidate.InstallPath {
		return errors.New("IOS_SIMULATOR_CAPTURE_HOST_IDENTITY_INVALID")
	}
	return nil
}
func readCaptureJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("IOS_SIMULATOR_CAPTURE_RECEIPT_TYPE_INVALID")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}
func captureFiles(folder string) (map[string]captureFile, error) {
	if err := localDirectory(folder); err != nil {
		return nil, err
	}
	files := map[string]captureFile{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("IOS_SIMULATOR_CAPTURE_FILE_TYPE_INVALID")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, e := io.Copy(hash, file)
		err = errors.Join(e, file.Close())
		if err != nil {
			return fmt.Errorf("capture component inventory: %w", err)
		}
		relative, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		files[relative] = captureFile{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size}
		return nil
	})
	return files, err
}
