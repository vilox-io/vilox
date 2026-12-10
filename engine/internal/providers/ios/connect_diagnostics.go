package ios

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// The physical executor speaks through the paired CoreDevice tunnel, whose
// IPv6 address Apple reassigns every time usbmuxd rebuilds the tunnel. The
// preparation plan records the address valid at plan time; the runner binds
// it once and keeps listening on it for its lifetime, so that recorded
// endpoint stays the session's correct destination. What must never happen
// is the inverse assumption baked into the old transport: that the frozen
// address is still right after the tunnel drifted. Every new connection
// re-reads CoreDevice and dials the tunnel address the device reports now.
// An already-open connection is never migrated — it either still reaches the
// live runner or it is broken and its replacement dials the fresh address.

// tunnelAddress re-reads this device's current CoreDevice tunnel address and
// confirms it still serves the port this preparation's runner bound. It is
// the same authoritative observation prepare uses, repeated at dial time;
// there is no cache because the tunnel owner does not notify.
func (p *Provider) tunnelAddress(ctx context.Context, r contracts.PreparationRecord, wantPort string) (string, error) {
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator {
		return "", errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	endpoint, _, err := providers.IOSControlRoute(ctx, p.Tool, udid)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("IOS_DEVICE_TUNNEL_ADDRESS_INVALID")
	}
	if parsed.Port() != wantPort {
		// The tunnel is up but no longer terminates at the executor's fixed
		// listener. Connecting anyway would speak HTTP to an arbitrary service
		// or to nothing at all; the preparation must be rebuilt.
		return "", &providers.CodedCause{Code: "IOS_DEVICE_TUNNEL_PORT_MISMATCH", Cause: fmt.Errorf("tunnel port %s, runner port %s", parsed.Port(), wantPort)}
	}
	return parsed.Hostname(), nil
}

// dialPreparedPhysical opens the executor connection for one physical-device
// preparation. The dialer pins the runner's fixed listener port and resolves
// the tunnel host on every new connection, so a tunnel rebuild during a run
// fails exactly the connections in flight at that moment and transparently
// reaches the same runner — still listening on the device's fixed port —
// through the rebuilt tunnel on the next connection.
func (p *Provider) dialPreparedPhysical(ctx context.Context, r contracts.PreparationRecord, endpoint string) (*providers.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Port() == "" {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	port := parsed.Port()
	resolver := func(dialCtx context.Context) (string, error) {
		host, err := p.tunnelAddress(dialCtx, r, port)
		if err != nil {
			slog.WarnContext(dialCtx, "iOS tunnel address resolution failed",
				"deviceId", r.DeviceID, "preparationId", r.PreparationID, "causes", providers.FailureCauses(err))
		}
		return host, err
	}
	return providers.NewAgentWithResolver(endpoint, resolver)
}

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
	// ConnectPrepared reaches the Provider's OpenPreparedAgent hook, which
	// binds physical sessions to the tunnel-resolving dialer. This wrapper
	// adds no second connection path; it only reclassifies the one failure
	// the operator can act on.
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
