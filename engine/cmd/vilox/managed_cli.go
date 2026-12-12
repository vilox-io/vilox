package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/vilox-io/vilox/engine/internal/payload"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

func activeCLI(paths runtimecontrol.Paths, running string) (runtimecontrol.Installed, string, error) {
	var active runtimecontrol.Installed
	if err := paths.Read("active", &active); err != nil {
		return active, "", err
	}
	directory := active.Version + "-" + active.InstallationID
	base := filepath.Join(paths.Root, "versions", directory)
	if !strings.HasPrefix(active.InstallationID, "install_") || filepath.Base(directory) != directory ||
		active.Manifest != filepath.Join(base, "manifest.json") {
		return active, "", errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
	}
	root, err := filepath.EvalSymlinks(paths.Root)
	if err != nil {
		return active, "", err
	}
	cli, err := filepath.EvalSymlinks(filepath.Join(base, "bin", "vilox"))
	if err != nil {
		return active, "", err
	}
	if cli != filepath.Join(root, "versions", directory, "bin", "vilox") {
		return active, "", errors.New("PAYLOAD_PATH_ESCAPES_BUNDLE")
	}
	if cli == running {
		if active.Version != buildVersion {
			return active, "", errors.New("RUNTIME_CLI_VERSION_MISMATCH")
		}
		return active, cli, nil
	}
	manifest, err := payload.Load(active.Manifest)
	if err != nil {
		return active, "", err
	}
	if manifest.Version != active.Version || manifest.BuildID != active.BuildID || manifest.InstallationID != active.InstallationID {
		return active, "", errors.New("RUNTIME_INSTALLED_IDENTITY_INVALID")
	}
	return active, cli, nil
}

func followManagedCLI() (bool, error) {
	executable, err := os.Executable()
	if err != nil {
		return false, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return false, err
	}
	base := filepath.Dir(filepath.Dir(executable))
	versions := filepath.Dir(base)
	if filepath.Base(versions) != "versions" || !strings.Contains(filepath.Base(base), "-install_") ||
		executable != filepath.Join(base, "bin", "vilox") {
		return false, nil
	}
	paths, err := runtimecontrol.DefaultPaths()
	if err != nil {
		return false, err
	}
	root, err := filepath.EvalSymlinks(paths.Root)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || versions != filepath.Join(root, "versions") {
		return false, err
	}
	_, cli, err := activeCLI(paths, executable)
	if err != nil {
		return false, err
	}
	if executable != cli {
		return false, syscall.Exec(cli, append([]string{cli}, os.Args[1:]...), os.Environ())
	}
	return true, nil
}
