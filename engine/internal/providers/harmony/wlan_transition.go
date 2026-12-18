package harmony

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// A WLAN change can put a different phone at the original TCP address.
// Recheck the device before starting a new Settings visit or leaving it.
func (p *Provider) verifyWLANPhone(ctx context.Context, d contracts.Device) error {
	if d.Kind != "physical" || !providers.WirelessNetworkAddress(d.DebugTarget) {
		return nil
	}
	udid, err := p.hardwareIdentity(ctx, d)
	if err != nil {
		return err
	}
	if d.PlatformIdentityRef != "harmony:"+udid {
		return errors.New("HARMONY_WIRELESS_HARDWARE_MISMATCH")
	}
	return nil
}

// A failed settings dump during Save may be the first observation of the
// WLAN change. finishWLANSave confirms the exact phone and republishes the
// prepared forwards before the Save is treated as confirmed.
func (p *Provider) awaitWirelessSave(ctx context.Context, d contracts.Device, tapErr error, savedPage func([]wlanNode) bool) error {
	ctx, cancel := context.WithTimeout(ctx, settingsScanTimeout)
	defer cancel()
	for {
		nodes, readErr := p.settingsTreeClean(ctx, d)
		if readErr != nil || tapErr != nil || savedPage(nodes) {
			if err := p.finishWLANSave(ctx, d); err != nil {
				return errors.Join(err, tapErr, readErr)
			}
			return nil
		}
		if err := sleepCtx(ctx, 700); err != nil {
			return err
		}
	}
}

// HDC can already report Connected after Save while its port mappings are
// still gone. Publish the prepared routes on the verified phone in both cases.
func (p *Provider) finishWLANSave(ctx context.Context, d contracts.Device) error {
	state, err := p.hdcTCPTargetState(ctx, d.DebugTarget)
	if err != nil {
		return err
	}
	switch state {
	case "Connected":
	case "Offline":
		if err := p.connectWirelessCarrier(ctx, d.DebugTarget); err != nil {
			return err
		}
		slog.InfoContext(ctx, "harmony WLAN save switched HDC link", "deviceId", d.DeviceID)
	case "Unauthorized":
		return errors.New("HARMONY_WIRELESS_AUTHORIZATION_REQUIRED")
	default:
		return errors.New("HARMONY_WLAN_TRANSITION_NOT_OBSERVED")
	}
	// The target is already selected. Verify the exact phone on the live
	// carrier before republishing ports, without probing unrelated devices.
	if err := p.verifyWLANPhone(ctx, d); err != nil {
		return err
	}
	if d.PreparationID == "" {
		return nil
	}
	if err := p.PublishHarmonyForwards(ctx, d); err != nil {
		return err
	}
	if err := p.publishEditorRoute(ctx, d); err != nil {
		return err
	}
	hello, err := p.CurrentHello(ctx, d)
	if err != nil {
		return err
	}
	if err := providers.ValidateHello(hello, d); err != nil {
		return err
	}
	if hello.Session.SessionID != d.SessionID {
		return errors.New("NATIVE_SESSION_CHANGED")
	}
	return nil
}

// hdcTCPTargetState reads the exact HDC state of one TCP target row. The
// inventory is validated by the same parseHDCTargets contract the provider
// relies on; the raw row is then interpreted without flattening Offline,
// Ready, and Unknown into one failure code.
func (p *Provider) hdcTCPTargetState(ctx context.Context, target string) (string, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"list", "targets", "-v"}, Timeout: 3 * time.Second})
	if err != nil {
		return "", err
	}
	if _, _, err = parseHDCTargets(raw); err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line) // Already validated by parseHDCTargets.
		if len(fields) >= 3 && fields[0] == target && fields[1] == "TCP" {
			return fields[2], nil
		}
	}
	return "", errors.New("HARMONY_WLAN_TRANSITION_NOT_OBSERVED")
}
