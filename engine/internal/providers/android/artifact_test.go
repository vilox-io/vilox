package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPKQualificationReadsSelectedSDKAndABI(t *testing.T) {
	sdk := t.TempDir()
	bin := filepath.Join(sdk, "build-tools", "35.0.0")
	_ = os.MkdirAll(bin, 0700)
	t.Setenv("ANDROID_HOME", sdk)
	badging := "package: name='dev.vilox.demo'\nminSdkVersion:'35'\nnative-code: 'arm64-v8a'\n"
	if err := os.WriteFile(filepath.Join(bin, "aapt2"), []byte("#!/bin/sh\ncat <<'BADGE'\n"+badging+"BADGE\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, which := range []string{"compatible", "old SDK", "wrong ABI", "wrong identity"} {
		t.Run(which, func(t *testing.T) {
			serial, version, abi := testSerial, "35", "arm64-v8a"
			switch which {
			case "old SDK":
				version = "34"
			case "wrong ABI":
				abi = "x86_64"
			case "wrong identity":
				serial = "OTHER_DEVICE"
			}
			body := "case \"$4\" in *\"'ro.kernel.qemu'\"*) printf '0\\n';; *\"'ro.serialno'\"*) printf '" + serial + "\\n';; *\"'ro.build.version.sdk'\"*) printf '" + version + "\\n';; *\"'ro.product.cpu.abilist'\"*) printf '" + abi + "\\n';; *) exit 9;; esac\n"
			tool := androidFakeTool(t, body)
			p := New(tool, nil)
			err := p.ValidateInstallArtifact(context.Background(), contracts.Device{Platform: "android", Kind: "physical", DebugTarget: "emulator-5580", PlatformIdentityRef: "android:" + testSerial}, "dev.vilox.demo", "frozen.apk")
			if which == "compatible" && err != nil {
				t.Fatal(err)
			}
			if which != "compatible" && err == nil {
				t.Fatal("incompatible material admitted")
			}
			if err != nil && strings.Contains(err.Error(), "exit status") {
				t.Fatal("unexpected command", err)
			}
		})
	}
}
