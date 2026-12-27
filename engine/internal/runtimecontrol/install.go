package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/internal/payload"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const warmSecurityValidationTimeout = 10 * time.Second

type Installed struct {
	Manifest       string `json:"manifest"`
	Version        string `json:"version"`
	BuildID        string `json:"buildId"`
	InstallationID string `json:"installationId"`
}

func (p Paths) publishInstalled(ctx context.Context, installed Installed) (Installed, error) {
	if err := ctx.Err(); err != nil {
		return Installed{}, err
	}
	return installed, p.Write("active", installed)
}

// Install publishes one complete versioned runtime outside App and plugin caches.
// Reusing a build validates its manifests and the managed companion App.
// It never hashes the full runtime payload.
// Installing never terminates a running Engine: the engine lock is the
// liveness fact, so a build switch requires an explicit stop first. Starting
// is a separate operator action; the managed runtime is published even when
// no Engine runs afterwards.
func (p Paths) Install(ctx context.Context, source string) (Installed, error) {
	installed, _, err := p.install(ctx, source, true, nil)
	return installed, err
}

// InstallUpdate publishes a verified update payload beside a running Engine.
// Where Install refuses to switch builds under a running Engine, the update
// path publishes deliberately: the immutable versions/ tree means the running
// process's files never change under it, the active.json flip is atomic, and
// whether the Engine restarts into the new build is the update state
// machine's decision — never the installer's. Every payload validation
// (payload.Load, preserveSigningIdentity, fsync chain, atomic rename) is
// identical to Install's. A feed supplies its version ordering. A nil
// comparator selects an explicit local runtime, including an older one.
// The second result reports that the active runtime was already current.
func (p Paths) InstallUpdate(ctx context.Context, source string, newer func(candidate, active string) bool) (Installed, bool, error) {
	return p.install(ctx, source, false, newer)
}

func (p Paths) install(ctx context.Context, source string, requireStopped bool, newer func(candidate, active string) bool) (Installed, bool, error) {
	lock, err := p.Lock(ctx, "bootstrap", true)
	if err != nil {
		return Installed{}, false, err
	}
	defer lock.Close()
	source, err = filepath.Abs(source)
	if err != nil {
		return Installed{}, false, err
	}
	if err = localDirectory(source); err != nil {
		return Installed{}, false, err
	}
	manifest, err := payload.Load(filepath.Join(source, "manifest.json"))
	if err != nil {
		return Installed{}, false, err
	}
	var active Installed
	if readErr := p.Read("active", &active); readErr == nil {
		expected := filepath.Join(p.Root, "versions", active.Version+"-"+active.InstallationID, "manifest.json")
		if active.InstallationID == "" || active.Manifest != expected {
			return Installed{}, false, errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
		}
		// A different CLI may have selected a newer build during the download.
		if newer != nil && !newer(manifest.Version, active.Version) {
			return active, true, nil
		}
	} else if !os.IsNotExist(readErr) {
		return Installed{}, false, readErr
	}
	installed, err := p.installLocked(ctx, source, manifest, active, requireStopped)
	return installed, false, err
}

// The caller holds bootstrap throughout selection and publication.
func (p Paths) installLocked(ctx context.Context, source string, manifest payload.Manifest, active Installed, requireStopped bool) (Installed, error) {
	var zero Installed
	var err error
	previousExecutables := []string{filepath.Join(p.Root, "Vilox Engine")}
	if active.Manifest != "" {
		previousExecutables = append(previousExecutables, filepath.Join(filepath.Dir(active.Manifest), "bin", "vilox-engine"))
	}
	if active.BuildID == manifest.BuildID && active.Version == manifest.Version {
		if _, err = payload.Load(active.Manifest); err != nil {
			return zero, err
		}
		base := filepath.Dir(active.Manifest)
		if err = preserveSigningIdentity(ctx, []string{filepath.Join(base, "bin", "vilox-engine"), filepath.Join(base, "bin", "vilox")}, previousExecutables...); err != nil {
			return zero, err
		}
		return p.publishInstalled(ctx, active)
	}
	if requireStopped {
		// The engine lock is the liveness fact: a running Engine holds it
		// until its process exits. Installation never terminates one behind
		// the operator's back.
		engineLock, err := p.Lock(ctx, "engine", false)
		if err != nil {
			if errs.HasCode(err, "RUNTIME_IN_USE") {
				return zero, errors.New("RUNTIME_UPDATE_REQUIRES_STOP")
			}
			return zero, err
		}
		defer engineLock.Close()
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
	if err = ctx.Err(); err != nil {
		return zero, err
	}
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
	warmSecurityValidation(destination)
	return p.publishInstalled(ctx, installed)
}

// macOS verifies an adhoc-signed binary synchronously on its first execution:
// dyld blocks on a security daemon round-trip that normally costs ~300ms but
// can hang indefinitely when the daemon is degraded, which surfaces far later
// as a frozen worker. Every install produces fresh inodes, so the first-run
// penalty is unavoidable — but it can be paid here, at install time, instead
// of inside the first run.start. Execution failure is irrelevant: the binary
// only has to be opened once for the validation to complete, so the result is
// deliberately discarded. A bounded context keeps a degraded daemon from
// blocking the install itself.
func warmSecurityValidation(destination string) {
	esbuild := filepath.Join(destination, "worker", "node_modules", "@esbuild", "darwin-arm64", "bin", "esbuild")
	if _, err := os.Stat(esbuild); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), warmSecurityValidationTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, esbuild, "--version").Run()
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
	_, copyErr := io.Copy(output, input)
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
