package ios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// RunnerBrandTool is the packaged copy of device/ios/brand-runner.py. The
// Engine invokes it instead of re-implementing Runner re-signing: entitlement
// shaping, profile validation, certificate authorization and signature
// verification already live there exactly once.
const runnerBrandTool = "brand-runner.py"

// iosPythonTool locates the interpreter the packaged brand-runner.py script
// needs. macOS no longer ships python2, and Xcode project post-actions already
// invoke this same script through /usr/bin/env python3, so python3 is part of
// the documented host contract for building or re-signing the Runner.
func iosPythonTool() (string, error) {
	for _, candidate := range []string{"/usr/bin/python3", "/opt/homebrew/bin/python3", "/usr/local/bin/python3"} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return candidate, nil
		}
	}
	return "", errors.New("IOS_SIGNING_PYTHON_UNAVAILABLE")
}

// BrandScript is the payload path of brand-runner.py, configured beside the
// physical executor artifact. A bare engine without a payload cannot re-sign
// the physical Runner.
func (p *Provider) brandScript() (string, error) {
	if p.RunnerBrandScript == "" {
		return "", errors.New("IOS_SIGNING_TOOL_UNAVAILABLE")
	}
	info, err := os.Stat(p.RunnerBrandScript)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("IOS_SIGNING_TOOL_UNAVAILABLE")
	}
	return p.RunnerBrandScript, nil
}

// runnerProductsDir is the directory brand-runner.py expects as --products:
// the one directly containing ViloxAutomation-Runner.app. Frozen preparation
// products keep the xcodebuild layout, where the app sits inside the
// Debug-iphoneos products directory.
func runnerProductsDir(products string) (string, error) {
	for _, candidate := range []string{products, filepath.Join(products, "Debug-iphoneos")} {
		if info, err := os.Stat(filepath.Join(candidate, runnerAppName)); err == nil && info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("IOS_SIGNING_RUNNER_PRODUCT_MISSING")
}

// validatePhysicalSigningConfig checks the device-independent prerequisites
// of physical signing during planning.
func validatePhysicalSigningConfig(device contracts.Device) error {
	udid := device.DebugTarget
	if udid == "" || strings.ContainsAny(udid, " \t\r\n") {
		return errors.New("IOS_DEVICE_UDID_REQUIRED")
	}
	if _, err := iosPythonTool(); err != nil {
		return err
	}
	return nil
}

// preparePhysicalSigning always re-signs the frozen Runner copy with the
// operator-selected development identity and profile. The input artifact may
// be unsigned or pre-signed; either way only this preparation's exact profile
// decides the resulting bundle identity, entitlements, embedded profile and
// certificate. Re-signing a copy is idempotent because the payload artifact
// itself is never modified.
func (p *Provider) preparePhysicalSigning(ctx context.Context, r contracts.PreparationRecord, products string) error {
	fail := func(err error) error {
		return &providers.PrepareError{Code: err.Error(), BeforeEffect: true}
	}
	if err := validatePhysicalSigningConfig(r.BaseDevice); err != nil {
		return fail(err)
	}
	productsDir, err := runnerProductsDir(products)
	if err != nil {
		return fail(err)
	}
	config, err := providers.LoadIOSSigningConfig()
	if err != nil {
		return fail(err)
	}
	script, err := p.brandScript()
	if err != nil {
		return fail(err)
	}
	interpreter, err := iosPythonTool()
	if err != nil {
		return fail(err)
	}
	args := []string{script, "--resign-only", "--products", productsDir,
		"--signing-identity", config.Identity, "--runner-profile", config.Profile,
		"--device-udid", r.BaseDevice.DebugTarget,
		"--expected-runner-bundle-id", providers.Parameter(r, "runnerBundleId")}
	if _, err = providers.Run(ctx, providers.Command{Tool: interpreter, Args: args, Timeout: 2 * time.Minute}); err != nil {
		return fail(signingCommandFailure(err))
	}
	return nil
}

// signingCommandFailure maps the brand-runner.py exit onto the exact
// IOS_SIGNING_* code it printed. SystemExit carries the message on stderr;
// anything else means the re-signing tool itself failed before validation.
func signingCommandFailure(err error) error {
	var command *providers.CommandError
	if errors.As(err, &command) {
		for _, line := range strings.Split(string(command.Stderr), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "IOS_SIGNING_") || strings.HasPrefix(line, "IOS_DEVICE_") {
				return errors.New(line)
			}
		}
	}
	return errors.New("IOS_SIGNING_RESIGN_FAILED")
}

// configuredRunnerBundleID asks brand-runner.py to validate the operator-
// selected profile and print the exact Runner bundle identity it authorizes.
// The script remains the single implementation that decodes provisioning
// profiles, checks expiry/device coverage/certificate authorization, and
// derives the bundle identity. Planning needs that identity before the
// frozen copy exists because process replacement, the xctestrun test host,
// and installation all name the same bundle.
func configuredRunnerBundleID(ctx context.Context, p *Provider, device contracts.Device) (string, error) {
	if err := validatePhysicalSigningConfig(device); err != nil {
		return "", err
	}
	config, err := providers.LoadIOSSigningConfig()
	if err != nil {
		return "", err
	}
	script, err := p.brandScript()
	if err != nil {
		return "", err
	}
	interpreter, err := iosPythonTool()
	if err != nil {
		return "", err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: interpreter, Args: []string{script,
		"--print-runner-bundle-id", "--runner-profile", config.Profile,
		"--device-udid", device.DebugTarget}, Timeout: time.Minute})
	if err != nil {
		return "", signingCommandFailure(err)
	}
	bundleID := strings.TrimSpace(string(raw))
	if !providers.ValidAppID(bundleID) {
		return "", errors.New("IOS_SIGNING_PROFILE_APP_ID_MISMATCH")
	}
	return bundleID, nil
}
