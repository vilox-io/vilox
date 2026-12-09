package ios

import (
	"bytes"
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

// appleDevelopmentIdentity is the common name prefix of every Apple
// development signing certificate. Runner signing accepts no other identity
// kind, so autodiscovery enumerates exactly this class.
const appleDevelopmentIdentity = "Apple Development"

// pemCertificateBlocks splits concatenated PEM output into one slice per
// certificate block, in the order security printed them.
func pemCertificateBlocks(pemData []byte) [][]byte {
	const begin = "-----BEGIN CERTIFICATE-----"
	const end = "-----END CERTIFICATE-----"
	var blocks [][]byte
	rest := pemData
	for {
		start := bytes.Index(rest, []byte(begin))
		if start < 0 {
			return blocks
		}
		rest = rest[start:]
		close := bytes.Index(rest, []byte(end))
		if close < 0 {
			return blocks
		}
		block := rest[:close+len(end)]
		blocks = append(blocks, append([]byte(nil), block...))
		rest = rest[close+len(end):]
	}
}

// localDevelopmentCertificates autodiscovers this workstation's Apple
// development signing certificates straight from the keychain, without any
// operator configuration. The normal case is exactly one result; multiple
// results mean several Apple accounts or renewed certificates live here, and
// every one of them is a legitimate "already signed by this machine" answer.
func localDevelopmentCertificates(ctx context.Context) ([][]byte, error) {
	pem, err := providers.Run(ctx, providers.Command{Tool: "security", Args: []string{"find-certificate", "-c", appleDevelopmentIdentity, "-a", "-p"}, Timeout: time.Minute})
	if err != nil {
		return nil, errors.New("IOS_SIGNING_LOCAL_CERTIFICATE_UNAVAILABLE")
	}
	blocks := pemCertificateBlocks(pem)
	if len(blocks) == 0 {
		return nil, errors.New("IOS_SIGNING_LOCAL_CERTIFICATE_UNAVAILABLE")
	}
	certificates := make([][]byte, 0, len(blocks))
	for _, block := range blocks {
		der, err := providers.Run(ctx, providers.Command{Tool: "openssl", Args: []string{"x509", "-outform", "DER"}, Stdin: block, Timeout: time.Minute})
		if err != nil || len(der) == 0 {
			return nil, errors.New("IOS_SIGNING_LOCAL_CERTIFICATE_INVALID")
		}
		certificates = append(certificates, der)
	}
	return certificates, nil
}

// signerCertificateDER extracts the leaf certificate the Runner is currently
// signed with. An unsigned product carries no certificate and reports no match.
func signerCertificateDER(ctx context.Context, app string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "vilox-signer-cert-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	prefix := filepath.Join(dir, "leaf")
	// codesign writes leaf0/leaf1/... next to the prefix; the leaf certificate
	// is leaf0. Extraction fails on unsigned products, which is the mismatch
	// answer rather than an error worth surfacing.
	if _, err = providers.Run(ctx, providers.Command{Tool: "codesign", Args: []string{"-d", "--extract-certificates=" + prefix, app}, Timeout: time.Minute}); err != nil {
		return nil, nil
	}
	der, err := os.ReadFile(prefix + "0")
	if err != nil {
		return nil, nil
	}
	return der, nil
}

// runnerSignedWithAny reports whether the frozen Runner copy is already signed
// with one of this workstation's own development certificates. The payload is
// signed at build time on the operator's own machine, so in the normal case
// the certificate matches and preparation has nothing to re-sign. Re-signing
// is only meaningful when the payload carries a foreign build-time signature —
// a shared CI artifact or a workstation account change. An unsigned product
// has no signer certificate to compare, which is the plain mismatch answer.
func runnerSignedWithAny(ctx context.Context, app string, certificates [][]byte) bool {
	actual, err := signerCertificateDER(ctx, app)
	if err != nil || len(actual) == 0 {
		return false
	}
	for _, expected := range certificates {
		if bytes.Equal(actual, expected) {
			return true
		}
	}
	return false
}

// validatePhysicalSigningConfig checks the device-independent prerequisites
// of physical signing during planning. Signing configuration is deliberately
// not required here: whether the frozen Runner copy needs re-signing is
// decided per preparation against its actual signature, and only that path
// consumes the operator's configured material.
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

// preparePhysicalSigning first compares the frozen Runner copy's actual
// signature against this workstation's autodiscovered Apple development
// certificates. The payload ships unsigned, so the normal path is exactly one
// re-signing per preparation with the operator's configured material. A match
// — a preparation that already re-signed this frozen copy — skips the work
// idempotently, which keeps a retried or continued preparation cheap. Only
// the re-signing path consumes the operator's device-signing.json selection:
// identity and profile are inputs of the re-signing itself. brand-runner.py
// validates the profile (exact Runner App ID, expiry, device coverage,
// certificate authorization) and verifies the resulting signature; its
// IOS_SIGNING_* message becomes the preparation failure code.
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
	certificates, certErr := localDevelopmentCertificates(ctx)
	if certErr == nil && runnerSignedWithAny(ctx, filepath.Join(productsDir, runnerAppName), certificates) {
		return nil
	}
	// The frozen copy is not signed by any certificate of this machine, so it
	// must be re-signed. That path needs the operator's explicit selection;
	// autodiscovery never substitutes for it, because re-signing also requires
	// the matching provisioning profile, which only the configuration names.
	// A workstation with no development certificate at all cannot re-sign
	// either; its error is the more specific answer and wins.
	if certErr != nil {
		return fail(certErr)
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
		"--device-udid", r.BaseDevice.DebugTarget}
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
