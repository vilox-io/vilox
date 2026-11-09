package runtimecontrol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/localipc"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

const simulatorCaptureRelative = "native/ios-simulator-capture/Vilox Simulator Capture.app"
const simulatorCaptureReceipt = "native/ios-simulator-capture.json"

type captureFile struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type capturePayload struct {
	Format        string                 `json:"format"`
	Path          string                 `json:"path"`
	InstallPath   string                 `json:"installPath"`
	BuildIdentity string                 `json:"buildIdentity"`
	Sources       map[string]string      `json:"sourceSHA256"`
	Files         map[string]captureFile `json:"files"`
	Signed        bool                   `json:"signedWithProvisioningProfiles"`
	Readiness     string                 `json:"readiness"`
	Activated     bool                   `json:"activated"`
	Verified      bool                   `json:"captureVerified"`
}
type captureOwner struct {
	Format         string                 `json:"format"`
	Path           string                 `json:"path"`
	UID            int                    `json:"uid"`
	InstallationID string                 `json:"installationId"`
	BuildIdentity  string                 `json:"componentBuildIdentity"`
	Files          map[string]captureFile `json:"files"`
	Signed         bool                   `json:"signedWithProvisioningProfiles"`
	Activated      bool                   `json:"activatedByInstaller"`
}

// All entry points validate the same complete companion under the bootstrap
// lock. A verified active/approval-pending owner is deferred, never replaced.
// Installation never activates or deactivates an extension.
func (p Paths) installSimulatorCapture(ctx context.Context, base, installationID string) error {
	manifest, err := payload.Load(filepath.Join(base, "manifest.json"))
	if err != nil {
		return err
	}
	if _, present := manifest.Files[simulatorCaptureReceipt]; !present {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_RECEIPT_MISSING")
	}
	var candidate capturePayload
	if err = readCaptureJSON(filepath.Join(base, simulatorCaptureReceipt), &candidate); err != nil {
		if os.IsNotExist(err) {
			return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_RECEIPT_MISSING")
		}
		return err
	}
	readiness := "signing_required"
	if candidate.Signed {
		readiness = "platform_approval_required"
	}
	if candidate.Format != "vilox-ios-simulator-capture-payload/v1" || candidate.Path != simulatorCaptureRelative || candidate.InstallPath != iossimcapture.ManagedApplication || candidate.Activated || candidate.Verified || candidate.Readiness != readiness || len(candidate.Files) == 0 || len(candidate.Sources) == 0 {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_INVALID")
	}
	names := make([]string, 0, len(candidate.Sources))
	for name := range candidate.Sources {
		names = append(names, name)
	}
	sort.Strings(names)
	identity := sha256.New()
	for _, name := range names {
		fmt.Fprintf(identity, "%s:%s\n", name, candidate.Sources[name])
	}
	if hex.EncodeToString(identity.Sum(nil)) != candidate.BuildIdentity {
		return errors.New("IOS_SIMULATOR_CAPTURE_SOURCE_IDENTITY_INVALID")
	}
	app := filepath.Join(base, simulatorCaptureRelative)
	var build struct {
		Identity string            `json:"buildIdentity"`
		Sources  map[string]string `json:"sourceSHA256"`
		Signed   bool              `json:"signedWithProvisioningProfiles"`
	}
	if err = readCaptureJSON(filepath.Join(app, "Contents/Resources/build.json"), &build); err != nil {
		return err
	}
	if build.Identity != candidate.BuildIdentity || build.Signed != candidate.Signed || !reflect.DeepEqual(build.Sources, candidate.Sources) {
		return errors.New("IOS_SIMULATOR_CAPTURE_BUILD_IDENTITY_INVALID")
	}
	for relative, entry := range candidate.Files {
		payloadEntry, ok := manifest.Files[simulatorCaptureRelative+"/"+relative]
		if !ok || payloadEntry.Size != entry.Size {
			return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_INVENTORY_INVALID")
		}
	}
	for relative := range manifest.Files {
		if strings.HasPrefix(relative, simulatorCaptureRelative+"/") {
			if _, ok := candidate.Files[strings.TrimPrefix(relative, simulatorCaptureRelative+"/")]; !ok {
				return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_INVENTORY_INVALID")
			}
		}
	}
	files, err := captureFiles(app)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(files, candidate.Files) {
		return errors.New("IOS_SIMULATOR_CAPTURE_PAYLOAD_FILES_CHANGED")
	}
	if err = verifyCaptureBundles(ctx, app); err != nil {
		return err
	}
	if candidate.Signed {
		if err = verifyCaptureSignature(ctx, app); err != nil {
			return err
		}
	}
	destination := iossimcapture.ManagedApplication
	ownerDir := filepath.Join(p.Root, "managed-components")
	ownerPath := filepath.Join(ownerDir, "ios-simulator-capture.json")
	previous, err := os.Lstat(destination)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if previous != nil {
		stat, ok := previous.Sys().(*syscall.Stat_t)
		if !ok || !previous.IsDir() || previous.Mode()&os.ModeSymlink != 0 || stat.Uid != uint32(os.Getuid()) {
			return errors.New("IOS_SIMULATOR_CAPTURE_APPLICATION_OWNER_INVALID")
		}
		var owner captureOwner
		if err = readCaptureJSON(ownerPath, &owner); err != nil {
			return fmt.Errorf("IOS_SIMULATOR_CAPTURE_OWNER_HANDOVER_REQUIRED: %w", err)
		}
		if owner.Format != "vilox-managed-ios-simulator-capture/v1" || owner.Path != destination || owner.UID != os.Getuid() || owner.Activated {
			return errors.New("IOS_SIMULATOR_CAPTURE_OWNER_HANDOVER_REQUIRED")
		}
		oldFiles, e := captureFiles(destination)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(oldFiles, owner.Files) {
			return errors.New("IOS_SIMULATOR_CAPTURE_MANAGED_FILES_CHANGED")
		}
		if reflect.DeepEqual(oldFiles, files) {
			return nil
		}
		if owner.Signed {
			if !candidate.Signed {
				return errors.New("IOS_SIMULATOR_CAPTURE_SIGNED_REPLACEMENT_REQUIRED")
			}
			if err = verifyCaptureSignature(ctx, destination); err != nil {
				return err
			}
			if err = preserveSigningIdentity(ctx, []string{filepath.Join(app, "Contents/MacOS/ViloxSimulatorCapture")}, filepath.Join(destination, "Contents/MacOS/ViloxSimulatorCapture")); err != nil {
				return err
			}
			// Registration is global OS state. Observe it with the already verified
			// candidate controller rather than requiring the old reader to work.
			if err = captureReplacementIdle(ctx, app, candidate.BuildIdentity); err != nil {
				var deferred *simulatorCaptureDeferred
				if errors.As(err, &deferred) {
					return deferredSimulatorCapture(deferred.Pending.Reason, candidate.BuildIdentity, owner.BuildIdentity, destination)
				}
				return err
			}
		}
		command := exec.CommandContext(ctx, "/usr/sbin/lsof", "-t", "+D", destination)
		var diagnostic bytes.Buffer
		command.Stderr = &diagnostic
		output, e := command.Output()
		if diagnostic.Len() != 0 {
			return errors.New("IOS_SIMULATOR_CAPTURE_PROCESS_STATUS_UNAVAILABLE")
		}
		var exit *exec.ExitError
		if e != nil && (!errors.As(e, &exit) || exit.ExitCode() != 1 || len(bytes.TrimSpace(output)) != 0) {
			return fmt.Errorf("IOS_SIMULATOR_CAPTURE_PROCESS_STATUS_UNAVAILABLE: %w", e)
		}
		if len(bytes.TrimSpace(output)) > 0 {
			return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_REPLACEMENT_REQUIRES_STOP", candidate.BuildIdentity, owner.BuildIdentity, destination)
		}
	}
	if err = localipc.SecureDir(ownerDir); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(destination), ".vilox-ios-capture-")
	if err != nil {
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_APPLICATION_INSTALL_REQUIRED: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.RemoveAll(staging)
		}
	}()
	stage := filepath.Join(staging, filepath.Base(destination))
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	for relative, entry := range files {
		if err = ctx.Err(); err != nil {
			return err
		}
		to := filepath.Join(stage, relative)
		if err = os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		if err = copyRuntimeFile(root, relative, to, entry.Size); err != nil {
			return err
		}
	}
	copied, err := captureFiles(stage)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(copied, files) {
		return errors.New("IOS_SIMULATOR_CAPTURE_COPY_CHANGED")
	}
	if candidate.Signed {
		if err = verifyCaptureSignature(ctx, stage); err != nil {
			return err
		}
	}
	if err = syncDirectories(stage); err != nil {
		return err
	}
	current, e := os.Lstat(destination)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if (current == nil) != (previous == nil) || current != nil && !os.SameFile(current, previous) {
		return errors.New("IOS_SIMULATOR_CAPTURE_INSTALLATION_OWNER_CHANGED")
	}
	backup := filepath.Join(staging, "previous.app")
	if previous != nil {
		if err = os.Rename(destination, backup); err != nil {
			return err
		}
	}
	if err = os.Rename(stage, destination); err != nil {
		if previous != nil {
			restore := os.Rename(backup, destination)
			cleanup = restore == nil
			err = errors.Join(err, restore)
		}
		return err
	}
	owner := captureOwner{Format: "vilox-managed-ios-simulator-capture/v1", Path: destination, UID: os.Getuid(), InstallationID: installationID, BuildIdentity: candidate.BuildIdentity, Files: files, Signed: candidate.Signed}
	if err = writeCaptureOwner(ownerPath, owner); err != nil {
		rollback := os.Rename(destination, stage)
		if previous != nil {
			rollback = errors.Join(rollback, os.Rename(backup, destination))
		}
		cleanup = rollback == nil
		return errors.Join(err, rollback)
	}
	directory, err := os.Open(filepath.Dir(destination))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func captureReplacementIdle(ctx context.Context, app, identity string) error {
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(bounded, filepath.Join(app, "Contents/MacOS/ViloxSimulatorCapture"), "activation-status").Output()
	if err != nil {
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_ACTIVATION_STATUS_UNAVAILABLE: %w", err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	var state struct {
		Identity   string `json:"buildIdentity"`
		Properties *[]struct {
			BundleID string `json:"bundleID"`
			Enabled  *bool  `json:"enabled"`
			Awaiting *bool  `json:"awaitingUserApproval"`
		} `json:"properties"`
	}
	if json.Unmarshal(lines[len(lines)-1], &state) != nil || state.Identity != identity || state.Properties == nil {
		return errors.New("IOS_SIMULATOR_CAPTURE_ACTIVATION_STATUS_UNAVAILABLE")
	}
	// Validate the whole readback before interpreting any known busy fact.
	for _, property := range *state.Properties {
		if property.BundleID != iossimcapture.ProviderID || property.Enabled == nil || property.Awaiting == nil {
			return errors.New("IOS_SIMULATOR_CAPTURE_ACTIVATION_STATUS_UNAVAILABLE")
		}
	}
	for _, property := range *state.Properties {
		if *property.Awaiting {
			return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_SYSTEM_APPROVAL_REQUIRED", "", identity, app)
		}
		if *property.Enabled {
			return deferredSimulatorCapture("IOS_SIMULATOR_CAPTURE_REPLACEMENT_REQUIRES_DEACTIVATION", "", identity, app)
		}
	}
	return nil
}
func verifyCaptureBundles(ctx context.Context, app string) error {
	for relative, expected := range map[string]string{"": "dev.vilox.simulatorcapture", "Contents/Library/SystemExtensions/" + iossimcapture.ProviderID + ".systemextension": iossimcapture.ProviderID} {
		bundle := filepath.Join(app, relative)
		raw, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", filepath.Join(bundle, "Contents/Info.plist")).Output()
		if err != nil {
			return err
		}
		var info struct {
			ID         string `json:"CFBundleIdentifier"`
			Executable string `json:"CFBundleExecutable"`
		}
		if json.Unmarshal(raw, &info) != nil || info.ID != expected || info.Executable == "" || filepath.Base(info.Executable) != info.Executable {
			return errors.New("IOS_SIMULATOR_CAPTURE_BUNDLE_IDENTITY_INVALID")
		}
		executable, err := os.Lstat(filepath.Join(bundle, "Contents/MacOS", info.Executable))
		if err != nil {
			return err
		}
		if !executable.Mode().IsRegular() || executable.Mode()&0111 == 0 {
			return errors.New("IOS_SIMULATOR_CAPTURE_EXECUTABLE_INVALID")
		}
	}
	return nil
}
func verifyCaptureSignature(ctx context.Context, app string) error {
	for _, relative := range []string{"Contents/embedded.provisionprofile", "Contents/Library/SystemExtensions/" + iossimcapture.ProviderID + ".systemextension/Contents/embedded.provisionprofile"} {
		info, err := os.Lstat(filepath.Join(app, relative))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("IOS_SIMULATOR_CAPTURE_PROFILE_REQUIRED")
		}
	}
	if err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run(); err != nil {
		return fmt.Errorf("IOS_SIMULATOR_CAPTURE_SIGNATURE_INVALID: %w", err)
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
func captureFiles(app string) (map[string]captureFile, error) {
	if err := localDirectory(app); err != nil {
		return nil, err
	}
	files := map[string]captureFile{}
	err := filepath.WalkDir(app, func(path string, entry fs.DirEntry, err error) error {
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
			return err
		}
		relative, err := filepath.Rel(app, path)
		if err != nil {
			return err
		}
		files[relative] = captureFile{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size}
		return nil
	})
	return files, err
}
func writeCaptureOwner(path string, owner captureOwner) error {
	// Atomic publication shares the runtime's private owner directory, never the
	// application bundle's signed resources.
	raw, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ios-capture-owner-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
