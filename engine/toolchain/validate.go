// Package toolchain exposes the vendor validation shared by device discovery
// and plugins that drive the same platform tools.
package toolchain

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

const (
	adbArchiveID = "37.0.3"
	hdcArchiveID = "5.1.0.107"
)

// ManagedADBPath is the pinned managed adb path under the runtime root.
func ManagedADBPath() (string, error) {
	root, err := defaultRuntimeRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(ToolsRoot(root), "adb", adbArchiveID, "platform-tools", "adb"), nil
}

// ManagedHDCPath is the pinned managed hdc path under the runtime root.
func ManagedHDCPath() (string, error) {
	root, err := defaultRuntimeRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(ToolsRoot(root), "hdc", hdcArchiveID, "toolchains", "hdc"), nil
}

// ToolsRoot is the managed tool directory inside one Vilox runtime root. The
// runtime root is resolved once by the caller, so plugins and the Engine
// never derive the location twice.
func ToolsRoot(runtimeRoot string) string {
	return filepath.Join(runtimeRoot, "tools")
}

// defaultRuntimeRoot mirrors the Engine's runtime root resolution for callers
// outside the Engine process: VILOX_RUNTIME_ROOT wins when set, otherwise the
// per-user application support directory.
func defaultRuntimeRoot() (string, error) {
	if root := os.Getenv("VILOX_RUNTIME_ROOT"); root != "" {
		return filepath.Abs(root)
	}
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil || account.HomeDir == "" {
		return "", errors.New("RUNTIME_USER_HOME_UNAVAILABLE")
	}
	return filepath.Join(account.HomeDir, "Library", "Application Support", "dev.vilox.runtime"), nil
}

// ValidateADB admits only a regular executable named adb.
func ValidateADB(command string) error {
	if filepath.Base(command) != "adb" {
		return errors.New("Android adb tool unavailable")
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("Android adb tool unavailable")
	}
	return nil
}

// ValidateOpenHarmonyHDC proves a candidate belongs to the OpenHarmony
// toolchain rather than HMS Core's external bridge. Version strings and
// target-list output are identical between the two, so admission uses stable
// package artifacts next to the executable.
func ValidateOpenHarmonyHDC(command string) error {
	if filepath.Base(command) != "hdc" {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	dir := filepath.Dir(command)
	if _, err = os.Stat(filepath.Join(dir, "oh-uni-package.json")); err != nil {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	for _, external := range []string{"HdcExternal", "libexternal_hdc.dylib"} {
		if _, err = os.Stat(filepath.Join(dir, external)); err == nil {
			return errors.New("OpenHarmony hdc tool unavailable")
		}
	}
	return nil
}
