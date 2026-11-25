package runtimecontrol

import (
	"context"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/payload"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type Installed struct {
	Manifest                string                   `json:"manifest"`
	Version                 string                   `json:"version"`
	BuildID                 string                   `json:"buildId"`
	InstallationID          string                   `json:"installationId"`
	SimulatorCapturePending *SimulatorCapturePending `json:"simulatorCapturePending,omitempty"`
}

// Install publishes one complete versioned runtime outside App and plugin caches.
// Reusing a build validates its manifests and the managed companion App.
// A verified busy optional companion is explicitly deferred in Installed; the
// Engine can then reconcile its source before that same candidate is installed
// again to finish the companion replacement.
// It never hashes the full runtime payload.
// Installation does not start an Engine or replace any running payload.
func (p Paths) Install(ctx context.Context, source string) (Installed, error) {
	lock, err := p.Lock(ctx, "bootstrap", true)
	if err != nil {
		return Installed{}, err
	}
	defer lock.Close()
	return p.install(ctx, source, "")
}

// EnsureInstalled lets an entry point supply a first-install seed. An existing
// active installation belongs to the installer, not to the payload bundled with
// a long-lived client. Select and validate it under the same bootstrap lock so
// a concurrent installer cannot have its new selection replaced by that seed.
func (p Paths) EnsureInstalled(ctx context.Context, source string) (Installed, error) {
	lock, err := p.Lock(ctx, "bootstrap", true)
	if err != nil {
		return Installed{}, err
	}
	defer lock.Close()
	var active Installed
	if err = p.Read("active", &active); err == nil {
		expected := filepath.Join(p.Root, "versions", active.Version+"-"+active.InstallationID, "manifest.json")
		if active.InstallationID == "" || active.Manifest != expected {
			return Installed{}, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
		}
		manifest, loadErr := payload.Load(active.Manifest)
		if loadErr != nil {
			return Installed{}, loadErr
		}
		if manifest.Version != active.Version || manifest.BuildID != active.BuildID || manifest.InstallationID != active.InstallationID {
			return Installed{}, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
		}
		base := filepath.Dir(active.Manifest)
		executables := []string{filepath.Join(base, "bin", "vilox-engine"), filepath.Join(base, "bin", "vilox")}
		if err = preserveSigningIdentity(ctx, executables, filepath.Join(p.Root, "Vilox Engine"), executables[0]); err != nil {
			return Installed{}, err
		}
		// The explicit installer already published this payload. In particular,
		// a client built with an earlier Mac capture component cannot validate
		// the selected component against its own compiled source identity.
		// Leave installation untouched. Connect verifies the live runtime and
		// reports a protocol conflict if the client needs to be refreshed.
		return active, nil
	} else if !os.IsNotExist(err) {
		return Installed{}, err
	}
	return p.install(ctx, source, "")
}

// The caller holds bootstrap throughout selection and launch. Recovery also
// requires the exact interrupted instance and the independent engine lock.
func (p Paths) install(ctx context.Context, source, recoveryID string) (Installed, error) {
	var zero Installed
	source, err := filepath.Abs(source)
	if err != nil {
		return zero, err
	}
	if err = localDirectory(source); err != nil {
		return zero, err
	}
	manifest, err := payload.Load(filepath.Join(source, "manifest.json"))
	if err != nil {
		return zero, err
	}
	var active Installed
	reuse := false
	previousExecutables := []string{filepath.Join(p.Root, "Vilox Engine")}
	if readErr := p.Read("active", &active); readErr == nil {
		expected := filepath.Join(p.Root, "versions", active.Version+"-"+active.InstallationID, "manifest.json")
		if active.InstallationID == "" || active.Manifest != expected {
			return zero, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
		}
		if active.BuildID == manifest.BuildID && active.Version == manifest.Version {
			current, err := payload.Load(active.Manifest)
			if err != nil {
				return zero, err
			}
			if current.Version != active.Version || current.BuildID != active.BuildID || current.InstallationID != active.InstallationID {
				return zero, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
			}
			reuse = true
		}
		previousExecutables = append(previousExecutables, filepath.Join(filepath.Dir(active.Manifest), "bin", "vilox-engine"))
	} else if !os.IsNotExist(readErr) {
		return zero, readErr
	}
	if reuse {
		base := filepath.Dir(active.Manifest)
		if err = preserveSigningIdentity(ctx, []string{filepath.Join(base, "bin", "vilox-engine"), filepath.Join(base, "bin", "vilox")}, previousExecutables...); err != nil {
			return zero, err
		}
	}
	if reuse && recoveryID == "" {
		return p.publishInstalled(ctx, active)
	}
	engineLock, err := p.Lock(ctx, "engine", false)
	if err != nil {
		if errs.HasCode(err, "RUNTIME_IN_USE") {
			return zero, errors.New("RUNTIME_UPDATE_REQUIRES_STOP")
		}
		return zero, err
	}
	defer engineLock.Close()
	var instance Instance
	err = p.Read("instance", &instance)
	if recoveryID != "" {
		if err != nil || instance.RuntimeID != recoveryID {
			return zero, errors.New("RUNTIME_ID_MISMATCH")
		}
		if instance.Phase == "stopped" {
			return zero, errors.New("RUNTIME_RECOVERY_NOT_REQUIRED")
		}
	} else if err == nil && instance.Phase != "stopped" {
		return zero, errors.New("RUNTIME_UPDATE_REQUIRES_STOP")
	} else if err != nil && !os.IsNotExist(err) {
		return zero, err
	}
	if reuse {
		return p.publishInstalled(ctx, active)
	}
	if manifest.InstallationID != "" {
		// An explicitly selected installed payload already owns its durable files.
		// Switching builds must not create another copy or installation identity.
		expected := filepath.Join(p.Root, "versions", manifest.Version+"-"+manifest.InstallationID)
		if source != expected {
			return zero, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
		}
		if err = preserveSigningIdentity(ctx, []string{filepath.Join(source, "bin", "vilox-engine"), filepath.Join(source, "bin", "vilox")}, previousExecutables...); err != nil {
			return zero, err
		}
		installed := Installed{Manifest: filepath.Join(source, "manifest.json"), Version: manifest.Version, BuildID: manifest.BuildID, InstallationID: manifest.InstallationID}
		return p.publishInstalled(ctx, installed)
	}
	versions := filepath.Join(p.Root, "versions")
	if err = os.MkdirAll(versions, 0700); err != nil {
		return zero, err
	}
	staging, err := os.MkdirTemp(versions, ".install-")
	if err != nil {
		return zero, err
	}
	defer os.RemoveAll(staging)
	sourceRoot, err := os.OpenRoot(source)
	if err != nil {
		return zero, err
	}
	defer sourceRoot.Close()
	for relative, entry := range manifest.Files {
		if err = ctx.Err(); err != nil {
			return zero, err
		}
		to := filepath.Join(staging, relative)
		if err = os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return zero, err
		}
		if err = copyRuntimeFile(sourceRoot, relative, to, entry.Size); err != nil {
			return zero, err
		}
	}
	manifest.InstallationID = ID("install")
	raw, err := json.Marshal(manifest)
	if err != nil {
		return zero, err
	}
	if err = writeManifest(filepath.Join(staging, "manifest.json"), raw); err != nil {
		return zero, err
	}
	if _, err = payload.Load(filepath.Join(staging, "manifest.json")); err != nil {
		return zero, err
	}
	// Reject an identity change before publishing active.json. Checking the
	// copied files also covers Studio and direct CLI installs, not just Python.
	if err = preserveSigningIdentity(ctx, []string{filepath.Join(staging, "bin", "vilox-engine"), filepath.Join(staging, "bin", "vilox")}, previousExecutables...); err != nil {
		return zero, err
	}
	if err = syncDirectories(staging); err != nil {
		return zero, err
	}
	destination := filepath.Join(versions, manifest.Version+"-"+manifest.InstallationID)
	if err = os.Rename(staging, destination); err != nil {
		return zero, err
	}
	directory, err := os.Open(versions)
	if err != nil {
		return zero, err
	}
	if err = errors.Join(directory.Sync(), directory.Close()); err != nil {
		return zero, err
	}
	installed := Installed{Manifest: filepath.Join(destination, "manifest.json"), Version: manifest.Version, BuildID: manifest.BuildID, InstallationID: manifest.InstallationID}
	return p.publishInstalled(ctx, installed)
}

func copyRuntimeFile(source *os.Root, relative, destination string, size int64) error {
	input, err := source.Open(relative)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return errors.New("RUNTIME_COPY_SOURCE_SIZE_OR_TYPE_INVALID")
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	copied, copyErr := io.Copy(output, io.LimitReader(input, size+1))
	if copyErr == nil && copied != size {
		copyErr = errors.New("RUNTIME_COPY_SIZE_CHANGED")
	}
	if copyErr == nil {
		copyErr = output.Sync()
	}
	if copyErr == nil {
		mode := os.FileMode(0400)
		if info.Mode()&0111 != 0 {
			mode = 0500
		}
		copyErr = output.Chmod(mode)
	}
	return errors.Join(copyErr, output.Close())
}

func writeManifest(path string, raw []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

func syncDirectories(root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		directory, err := os.Open(path)
		if err != nil {
			return err
		}
		return errors.Join(directory.Sync(), directory.Close())
	})
}

func localDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("RUNTIME_SOURCE_DIRECTORY_REQUIRED")
	}
	return nil
}
