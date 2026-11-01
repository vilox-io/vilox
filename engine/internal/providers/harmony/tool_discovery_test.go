package harmony

import (
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func sdkTool(t *testing.T, root, relative string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func isolatedSDKEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{"PATH", "HDC_HOME", "OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "SDK_HOME"} {
		t.Setenv(key, "")
	}
}

func TestOfficialHDCDiscoveryUsesExplicitSDKLayoutAndExecutable(t *testing.T) {
	for _, environment := range []string{"OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "SDK_HOME"} {
		t.Run(environment, func(t *testing.T) {
			isolatedSDKEnvironment(t)
			root := t.TempDir()
			sdkTool(t, root, "9.0.0/toolchains/hdc", 0700)
			sdkTool(t, root, "99.0.0/toolchains/hdc", 0600)
			sdkTool(t, root, "default/openharmony/toolchains/hdc", 0700)
			expected := sdkTool(t, root, "26.0.0/toolchains/hdc", 0700)
			t.Setenv(environment, root)
			if found := providers.InstalledTool("hdc"); found != expected {
				t.Fatal("explicit SDK26 tool not found", found, expected)
			}
		})
	}
}

func TestOfficialHDCDiscoveryHonorsPathAndDirectSDK(t *testing.T) {
	isolatedSDKEnvironment(t)
	root := t.TempDir()
	expected := sdkTool(t, root, "toolchains/hdc", 0700)
	t.Setenv("OHOS_BASE_SDK_HOME", root)
	if found := providers.InstalledTool("hdc"); found != expected {
		t.Fatal(found, expected)
	}
	pathTool := sdkTool(t, root, "explicit-bin/hdc", 0700)
	t.Setenv("PATH", filepath.Dir(pathTool))
	if found := providers.InstalledTool("hdc"); found != pathTool {
		t.Fatal("explicit PATH tool replaced", found, pathTool)
	}
}

func TestOfficialHDCDiscoveryHonorsConfiguredToolDirectory(t *testing.T) {
	isolatedSDKEnvironment(t)
	root := t.TempDir()
	expected := sdkTool(t, root, "selected/hdc", 0700)
	t.Setenv("HDC_HOME", filepath.Dir(expected))
	if found := providers.InstalledTool("hdc"); found != expected {
		t.Fatal(found, expected)
	}
}
