package providers

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Discover the same official tool in documented local SDK locations; never substitute another control stack.
func InstalledTool(name string) string {
	if path, e := exec.LookPath(name); e == nil {
		return path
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
		candidates = []string{"/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc"}
	case "xcrun":
		candidates = []string{"/usr/bin/xcrun"}
	}
	for _, path := range candidates {
		if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path
		}
	}
	return name
}
