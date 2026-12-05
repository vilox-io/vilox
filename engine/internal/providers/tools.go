package providers

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	if path, e := exec.LookPath(name); e == nil {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{}
	switch name {
	case "adb":
		for _, base := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Android/sdk"), filepath.Join(home, "Library/Android/sdk")} {
			if base != "" {
				candidates = append(candidates, filepath.Join(base, "platform-tools/adb"))
			}
		}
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

// installedHDC treats HDC_HOME as the user's explicit choice. Automatic
// discovery considers every known SDK root and selects the newest API version
// instead of the first directory that happens to contain an hdc.
func installedHDC() (string, error) {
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
		os.Getenv("OHOS_BASE_SDK_HOME"),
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

// ValidateOpenHarmonyHDC proves a candidate belongs to the OpenHarmony
// toolchain control stack rather than HMS Core's external bridge. Version
// strings and target-list output are identical between the two, so admission
// uses stable package artifacts next to the executable instead.
func ValidateOpenHarmonyHDC(path string) error {
	if filepath.Base(path) != "hdc" {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	dir := filepath.Dir(path)
	if _, e = os.Stat(filepath.Join(dir, "oh-uni-package.json")); e != nil {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	for _, external := range []string{"HdcExternal", "libexternal_hdc.dylib"} {
		if _, e = os.Stat(filepath.Join(dir, external)); e == nil {
			return errors.New("OpenHarmony hdc tool unavailable")
		}
	}
	return nil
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
