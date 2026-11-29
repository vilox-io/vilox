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
	if path, e := exec.LookPath(name); e == nil {
		if name != "hdc" {
			return path, nil
		}
		if e = ValidateOpenHarmonyHDC(path); e == nil {
			return path, nil
		}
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
	case "hdc":
		if root := os.Getenv("HDC_HOME"); root != "" {
			candidates = append(candidates, filepath.Join(root, "hdc"))
		}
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
	case "xcrun":
		candidates = []string{"/usr/bin/xcrun"}
	}
	for _, path := range candidates {
		if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			if name == "hdc" {
				if e = ValidateOpenHarmonyHDC(path); e != nil {
					continue
				}
			}
			return path, nil
		}
	}
	if name == "hdc" {
		return "", errors.New("HARMONY_OPENHARMONY_HDC_UNCONFIRMED")
	}
	return name, nil
}

// HarmonyHDCServerEndpoint returns the loopback control endpoint dedicated to
// Vilox hdc clients. Keeping Engine operations off hdc's shared default server
// prevents another vendor control stack from becoming the implicit owner of
// device connections and forwards. It is not a device network setting.
func HarmonyHDCServerEndpoint() string {
	if value := os.Getenv("VILOX_HDC_SERVER"); value != "" {
		return value
	}
	return "127.0.0.1:15037"
}

// ValidateOpenHarmonyHDC proves a candidate belongs to the OpenHarmony
// toolchain control stack rather than HMS Core's external bridge. Version
// strings and target-list output are identical between the two, so admission
// uses stable package artifacts next to the executable instead.
func ValidateOpenHarmonyHDC(path string) error {
	if filepath.Base(path) != "hdc" {
		return errors.New("HARMONY_OPENHARMONY_HDC_UNCONFIRMED")
	}
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("HARMONY_OPENHARMONY_HDC_UNCONFIRMED")
	}
	dir := filepath.Dir(path)
	if _, e = os.Stat(filepath.Join(dir, "oh-uni-package.json")); e != nil {
		return errors.New("HARMONY_OPENHARMONY_HDC_UNCONFIRMED")
	}
	for _, external := range []string{"HdcExternal", "libexternal_hdc.dylib"} {
		if _, e = os.Stat(filepath.Join(dir, external)); e == nil {
			return errors.New("HARMONY_OPENHARMONY_HDC_UNCONFIRMED")
		}
	}
	return nil
}

// DevEco embeds default/openharmony; standalone OpenHarmony SDKs have numeric
// API-version directories (for example 26.0.0). An explicit tool on PATH wins.
func hdcSDKCandidates(root string) []string {
	result := []string{filepath.Join(root, "toolchains", "hdc")}
	type version struct {
		name  string
		parts []uint64
	}
	versions := []version{}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		parts := []uint64{}
		for _, part := range strings.Split(entry.Name(), ".") {
			number, err := strconv.ParseUint(part, 10, 64)
			if err != nil || strconv.FormatUint(number, 10) != part {
				parts = nil
				break
			}
			parts = append(parts, number)
		}
		if len(parts) > 0 {
			versions = append(versions, version{entry.Name(), parts})
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		left, right := versions[i].parts, versions[j].parts
		for n := 0; n < len(left) || n < len(right); n++ {
			var a, b uint64
			if n < len(left) {
				a = left[n]
			}
			if n < len(right) {
				b = right[n]
			}
			if a != b {
				return a > b
			}
		}
		return versions[i].name > versions[j].name
	})
	for _, version := range versions {
		result = append(result, filepath.Join(root, version.name, "toolchains", "hdc"))
	}
	return append(result, filepath.Join(root, "default", "openharmony", "toolchains", "hdc"))
}
