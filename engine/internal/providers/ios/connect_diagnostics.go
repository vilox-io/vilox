package ios

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// runnerTrustMarkers are the XCTest/devicectl stderr fragments that only ever
// appear when the Runner's provisioning profile has not been explicitly
// trusted on the device. They come from the platform itself, so their presence
// in the runner receipt is authoritative evidence rather than a guess.
var runnerTrustMarkers = []string{
	"has not been explicitly trusted by the user",
	"Developer App Certificate is not trusted",
	"profile has not been explicitly trusted",
}

// runnerReceiptTail decodes one base64 stdout/stderr tail of a runner terminal
// receipt. A receipt that cannot be decoded is not evidence; the caller treats
// it as absent.
func runnerReceiptTail(raw json.RawMessage) string {
	var encoded string
	if err := json.Unmarshal(raw, &encoded); err != nil {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(decoded)
}

// runnerTerminalEvidence reads the runner terminal receipt written for this
// preparation, if one exists. The launcher writes it when the xcodebuild host
// process exits, so by the time native_connect observes the early exit the
// receipt is already on disk.
func runnerTerminalEvidence(p *Provider, r contracts.PreparationRecord) (stdout, stderr string, ok bool) {
	path := filepath.Join(providers.PreparationDir(p.Registry, r), "runner-diagnostics", "terminal.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	var receipt struct {
		Stdout struct {
			Tail json.RawMessage `json:"tail"`
		} `json:"stdout"`
		Stderr struct {
			Tail json.RawMessage `json:"tail"`
		} `json:"stderr"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return "", "", false
	}
	return runnerReceiptTail(receipt.Stdout.Tail), runnerReceiptTail(receipt.Stderr.Tail), true
}

// signingIdentityCommonName extracts the human-readable signer name the user
// must trust, preferring the configured identity. The device trust prompt and
// the Settings entry both carry exactly this common name.
func signingIdentityCommonName() string {
	config, err := providers.LoadIOSSigningConfig()
	if err != nil || config.Identity == "" {
		return ""
	}
	return config.Identity
}

// connectPreparedPhysical wraps the shared connect step for a physical device.
// When the launcher exits before the Runner's first hello, the generic
// NATIVE_LAUNCHER_EXITED_BEFORE_HELLO answer hides the one cause the operator
// can actually fix: an untrusted development certificate. The runner receipt
// carries the platform's own words for that case, so this wrapper reads them
// back and returns the precise, actionable code instead. Every other failure
// shape passes through unchanged.
func (p *Provider) connectPreparedPhysical(ctx context.Context, r contracts.PreparationRecord, index int, endpoint string) (providers.PreparationResult, error) {
	result, err := p.ConnectPrepared(ctx, r, index, endpoint)
	if err == nil {
		return result, nil
	}
	if !strings.Contains(err.Error(), "NATIVE_LAUNCHER_EXITED_BEFORE_HELLO") {
		return result, err
	}
	_, stderr, ok := runnerTerminalEvidence(p, r)
	if !ok {
		return result, err
	}
	trusted := false
	for _, marker := range runnerTrustMarkers {
		if strings.Contains(stderr, marker) {
			trusted = true
			break
		}
	}
	if !trusted {
		return result, err
	}
	identity := signingIdentityCommonName()
	detail := "trust the Apple Development certificate on the device: Settings -> General -> VPN & Device Management"
	if identity != "" {
		detail = "trust " + identity + " on the device: Settings -> General -> VPN & Device Management"
	}
	return providers.PreparationResult{}, &providers.PrepareError{
		Code:         "IOS_RUNNER_CERTIFICATE_NOT_TRUSTED",
		BeforeEffect: true,
		Cause:        errors.New(detail),
	}
}
