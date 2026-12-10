package ios

import (
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// newRunnerAccessToken mints the per-preparation credential a wildcard
// runner demands. 32 hex characters carry 128 bits, so a LAN passer-by cannot
// brute-force it within the lifetime of one preparation.
func newRunnerAccessToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := crand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// The physical executor listens on a fixed device port. How a connection
// reaches it follows the model every working iOS automation stack uses:
// usbmuxd's Connect while the phone is attached over USB, the CoreDevice
// tunnel only when it is not. The tunnel half re-reads the address on every
// connection because Apple reassigns it when the tunnel rebuilds; the USB
// half is indifferent to tunnel state entirely. Neither carrier's facts are
// ever frozen into the session.

// tunnelAddress re-reads this device's current CoreDevice tunnel address at
// dial time. There is no cache because the tunnel owner does not notify, and
// its absence only means the tunnel branch cannot serve — a USB-attached
// phone is unaffected because usbmuxd reaches the runner directly.
func (p *Provider) tunnelAddress(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator {
		return "", errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	return providers.IOSTunnelAddress(ctx, p.Tool, udid)
}

// usbAttached reports whether usbmuxd currently lists this phone on USB.
// A usbmuxd read failure is absence evidence, not a hard error: the tunnel
// carrier is still tried, and the dial's own error chain records both.
func (p *Provider) usbAttached(ctx context.Context, r contracts.PreparationRecord) bool {
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator {
		return false
	}
	mux, raw, stop, err := providers.OpenIOSMux(ctx)
	if err != nil {
		return false
	}
	defer stop()
	defer raw.Close()
	devices, err := providers.ReadIOSMuxDevices(mux)
	if err != nil {
		return false
	}
	for _, device := range devices {
		if device.Properties.ConnectionType == "USB" && device.Properties.SerialNumber == udid {
			return true
		}
	}
	return false
}

// dialPreparedPhysical opens the executor connection for one physical-device
// preparation. The dialer picks the carrier per connection: usbmuxd while
// the cable is attached (the drift-proof carrier), the re-resolved tunnel
// otherwise. Connections in flight when a carrier dies fail honestly; their
// replacements use whatever the phone offers at that moment.
func (p *Provider) dialPreparedPhysical(ctx context.Context, r contracts.PreparationRecord, endpoint string) (*providers.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Port() == "" {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator {
		return nil, errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	dial := providers.IOSPhysicalDialer(udid, port,
		func(dialCtx context.Context) bool { return p.usbAttached(dialCtx, r) },
		func(dialCtx context.Context) (string, error) {
			host, err := p.tunnelAddress(dialCtx, r)
			if err != nil {
				slog.WarnContext(dialCtx, "iOS tunnel address resolution failed",
					"deviceId", r.DeviceID, "preparationId", r.PreparationID, "causes", providers.FailureCauses(err))
			}
			return host, err
		})
	agent, err := providers.NewAgentWithDialer(endpoint, dial)
	if err != nil {
		return nil, err
	}
	// The wildcard runner refuses any request without this preparation's
	// token. It comes from the binding configure wrote, never from the
	// network, and the transport attaches it to every call including MJPEG.
	agent.AccessToken = providers.BindingString(r, "accessToken")
	if agent.AccessToken == "" {
		return nil, errors.New("IOS_RUNNER_ACCESS_TOKEN_REQUIRED")
	}
	return agent, nil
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

// connectPreparedPhysical translates early launcher exits when XCTest reports
// an actionable device setup issue in the terminal receipt.
func (p *Provider) connectPreparedPhysical(ctx context.Context, r contracts.PreparationRecord, index int, endpoint string) (providers.PreparationResult, error) {
	// ConnectPrepared reaches the Provider's OpenPreparedAgent hook, which
	// binds physical sessions to the tunnel-resolving dialer.
	result, err := p.ConnectPrepared(ctx, r, index, endpoint)
	if err == nil {
		return result, nil
	}
	if !strings.Contains(err.Error(), "NATIVE_LAUNCHER_EXITED_BEFORE_HELLO") {
		return result, err
	}
	stdout, stderr, ok := runnerTerminalEvidence(p, r)
	if !ok {
		return result, err
	}
	const automationTimeout = "Timed out while enabling automation mode."
	if strings.Contains(stderr, automationTimeout) || strings.Contains(stdout, automationTimeout) {
		return providers.PreparationResult{}, &providers.PrepareError{
			Code:         "IOS_RUNNER_AUTOMATION_MODE_TIMEOUT",
			BeforeEffect: true,
			Cause:        errors.New("XCTest timed out while enabling automation mode. On the iPhone, check Settings → Developer → Enable UI Automation and confirm any system prompt before preparing again."),
		}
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
