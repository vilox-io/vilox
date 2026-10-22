package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Read the selected OS, not the desktop architecture: Android device and
// emulator APKs share a format but need a compatible SDK and native ABI.
func (p *Provider) ValidateInstallArtifact(ctx context.Context, d contracts.Device, app, artifact string) error {
	if !packageID.MatchString(app) {
		return errors.New("INSTALL_APP_ID_REQUIRED")
	}
	if err := validateReplacementAPK(ctx, app, artifact); err != nil {
		return err
	}
	aapt, err := androidTool("aapt2")
	if err != nil {
		return err
	}
	badging, err := providers.Run(ctx, providers.Command{Tool: aapt, Args: []string{"dump", "badging", artifact}})
	if err != nil {
		return err
	}
	min := regexp.MustCompile(`(?m)^minSdkVersion:'([0-9]+)'\r?$`).FindSubmatch(badging)
	if len(min) != 2 {
		return errors.New("APK_MIN_SDK_UNCONFIRMED")
	}
	minimum, _ := strconv.Atoi(string(min[1]))
	if err = p.verifyDeviceIdentity(ctx, d); err != nil {
		return err
	}
	sdk, err := p.shell(ctx, d, []string{"getprop", "ro.build.version.sdk"})
	actual, se := strconv.Atoi(strings.TrimSpace(string(sdk)))
	if err != nil || se != nil || actual < 1 {
		return errors.New("ANDROID_TARGET_SDK_UNCONFIRMED")
	}
	if actual < minimum {
		return errors.New("APK_MIN_SDK_NOT_SUPPORTED")
	}
	native := regexp.MustCompile(`(?m)^native-code: (.+)\r?$`).FindSubmatch(badging)
	if len(native) == 2 {
		supported, err := p.shell(ctx, d, []string{"getprop", "ro.product.cpu.abilist"})
		if err != nil {
			return errors.New("ANDROID_TARGET_ABI_UNCONFIRMED")
		}
		matches := regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(native[1], -1)
		compatible := false
		for _, abi := range androidABIs(string(supported)) {
			for _, m := range matches {
				if string(m[1]) == abi {
					compatible = true
				}
			}
		}
		if !compatible {
			return errors.New("APK_TARGET_ABI_MISMATCH")
		}
	}
	return nil
}
