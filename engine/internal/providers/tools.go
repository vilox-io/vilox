package providers

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

// Discover the same official tool in documented local SDK locations; never substitute another control stack.
func InstalledTool(name string) string {
	path, _ := InstalledToolE(name)
	return path
}

// InstalledToolE is the checked form of InstalledTool. It exists for control
// stacks where using the wrong vendor tool is actively harmful and must fail
// closed instead of silently falling through to PATH.
func InstalledToolE(name string) (string, error) {
	if name == "hdc" {
		return installedHDC()
	}
	if name == "adb" {
		return installedADB()
	}
	if path, e := exec.LookPath(name); e == nil {
		return path, nil
	}
	candidates := []string{}
	switch name {
	case "xcrun":
		candidates = []string{"/usr/bin/xcrun"}
	}
	for _, path := range candidates {
		if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return name, nil
}

func installedADB() (string, error) {
	home, _ := os.UserHomeDir()
	candidates := []string{}
	for _, base := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")} {
		if base != "" {
			candidates = append(candidates, filepath.Join(base, "platform-tools", "adb"))
		}
	}
	if path, err := exec.LookPath("adb"); err == nil {
		candidates = append(candidates, path)
	}
	for _, base := range []string{filepath.Join(home, "Android/sdk"), filepath.Join(home, "Library/Android/sdk")} {
		candidates = append(candidates, filepath.Join(base, "platform-tools", "adb"))
	}
	if path, err := toolchain.ManagedADBPath(); err == nil {
		candidates = append(candidates, path)
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return "adb", nil
}

// installedHDC treats OHOS_BASE_SDK_HOME as the official explicit choice; it
// points at an OpenHarmony SDK root. HDC_HOME remains an accepted input that
// points directly at the directory containing hdc. Automatic discovery
// considers every other known SDK root and selects the newest API version
// instead of the first directory that happens to contain an hdc.
func installedHDC() (string, error) {
	if root := os.Getenv("OHOS_BASE_SDK_HOME"); root != "" {
		return hdcFromSDKRoot(root)
	}
	if root := os.Getenv("HDC_HOME"); root != "" {
		path := filepath.Join(root, "hdc")
		if ValidateOpenHarmonyHDC(path) != nil {
			return "", errors.New("OpenHarmony hdc tool unavailable")
		}
		return path, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{}
	for _, root := range []string{
		os.Getenv("DEVECO_SDK_HOME"),
		os.Getenv("SDK_HOME"),
		"/Applications/DevEco-Studio.app/Contents/sdk",
		filepath.Join(home, "Library/Huawei/Sdk/openharmony"),
	} {
		if root != "" {
			candidates = append(candidates, hdcSDKCandidates(root)...)
		}
	}
	if path, err := exec.LookPath("hdc"); err == nil {
		candidates = append(candidates, path)
	}
	if path, err := toolchain.ManagedHDCPath(); err == nil {
		candidates = append(candidates, path)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareVersions(hdcVersion(candidates[i]), hdcVersion(candidates[j])) > 0
	})
	for _, path := range candidates {
		if ValidateOpenHarmonyHDC(path) == nil {
			return path, nil
		}
	}
	return "", errors.New("OpenHarmony hdc tool unavailable")
}

// hdcFromSDKRoot resolves one explicitly configured OpenHarmony SDK root and
// selects the newest valid toolchains copy inside it. An invalid explicit
// root fails closed instead of falling through to an unrelated installation.
func hdcFromSDKRoot(root string) (string, error) {
	candidates := hdcSDKCandidates(root)
	sort.SliceStable(candidates, func(i, j int) bool {
		return compareVersions(hdcVersion(candidates[i]), hdcVersion(candidates[j])) > 0
	})
	for _, path := range candidates {
		if ValidateOpenHarmonyHDC(path) == nil {
			return path, nil
		}
	}
	return "", errors.New("OpenHarmony hdc tool unavailable")
}

// ValidateOpenHarmonyHDC delegates to the toolchain package so downloaded and
// user-provided copies pass exactly the same vendor boundary.
func ValidateOpenHarmonyHDC(path string) error {
	return toolchain.ValidateOpenHarmonyHDC(path)
}

// DevEco embeds default/openharmony; standalone OpenHarmony SDKs have numeric
// API-version directories (for example 26.0.0).
func hdcSDKCandidates(root string) []string {
	result := []string{filepath.Join(root, "toolchains", "hdc")}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if _, ok := numericVersion(entry.Name()); ok {
			result = append(result, filepath.Join(root, entry.Name(), "toolchains", "hdc"))
		}
	}
	return append(result, filepath.Join(root, "default", "openharmony", "toolchains", "hdc"))
}

func numericVersion(name string) ([]uint64, bool) {
	parts := []uint64{}
	for _, part := range strings.Split(name, ".") {
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil || strconv.FormatUint(number, 10) != part {
			return nil, false
		}
		parts = append(parts, number)
	}
	return parts, len(parts) > 0
}

// hdcVersion reads the SDK version directory above toolchains. SDKs without a
// numeric directory (DevEco's default/openharmony) rank below versioned ones.
func hdcVersion(path string) []uint64 {
	parts, _ := numericVersion(filepath.Base(filepath.Dir(filepath.Dir(path))))
	return parts
}

func compareVersions(left, right []uint64) int {
	for index := 0; index < len(left) || index < len(right); index++ {
		var a, b uint64
		if index < len(left) {
			a = left[index]
		}
		if index < len(right) {
			b = right[index]
		}
		if a != b {
			if a > b {
				return 1
			}
			return -1
		}
	}
	return 0
}
