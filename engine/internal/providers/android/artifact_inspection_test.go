package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMobileArtifactInspectionPreservesToolFailure(t *testing.T) {
	sdk := t.TempDir()
	dir := filepath.Join(sdk, "build-tools", "36.0.0")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANDROID_HOME", sdk)
	tool := filepath.Join(dir, "aapt2")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nprintf 'artifact read denied\\n' >&2\nexit 23\n"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err := verifiedMobileAPKSigner(context.Background(), "/test/mobile.apk")
	var failure *providers.CommandError
	if !errors.As(err, &failure) || failure.ExitCode != 23 || string(failure.Stderr) != "artifact read denied\n" {
		t.Fatal("tool error disguised as package mismatch", err)
	}
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nprintf \"package: name='other.app'\\n\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = verifiedMobileAPKSigner(context.Background(), "/test/mobile.apk"); err == nil || err.Error() != "ANDROID_EXECUTOR_PACKAGE_MISMATCH" {
		t.Fatal("different package not rejected", err)
	}
}
