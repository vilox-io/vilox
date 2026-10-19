package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
)

var hardwareUDID = regexp.MustCompile(`(?m)^([A-Fa-f0-9]{64})\r?$`)
var bootUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (p *Provider) hardwareIdentity(ctx context.Context, d contracts.Device) (string, error) {
	out, err := p.shell(ctx, d, []string{"bm", "get", "--udid"})
	if err != nil {
		return "", err
	}
	matches := hardwareUDID.FindAllStringSubmatch(string(out), -1)
	if len(matches) != 1 {
		return "", errors.New("HARMONY_UDID_UNCONFIRMED")
	}
	return strings.ToUpper(matches[0][1]), nil
}

// HDC connect keys and TCP endpoints identify a carrier, not hardware. The
// canonical identity is shared by its USB and explicitly connected Wi-Fi aliases.
func (p *Provider) Discover(ctx context.Context) ([]contracts.Device, error) {
	devices, err := p.PlatformProvider.Discover(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]contracts.Device, 0, len(devices))
	for _, d := range devices {
		udid, err := p.hardwareIdentity(ctx, d)
		if err != nil {
			return nil, err
		}
		d.PlatformIdentityRef = "harmony:" + udid
		result = append(result, d)
	}
	return result, nil
}

func (p *Provider) verifyPreparationIdentity(ctx context.Context, r contracts.PreparationRecord) error {
	expected := providers.BindingString(r, "harmonyUDID")
	if !hardwareUDID.MatchString(expected) || r.BaseDevice.PlatformIdentityRef != "harmony:"+expected {
		return errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	observed, err := p.hardwareIdentity(ctx, r.BaseDevice)
	if err != nil || observed != expected {
		return errors.New("HARMONY_DEBUG_CARRIER_IDENTITY_CHANGED")
	}
	if expectedBoot := providers.BindingString(r, "harmonyBootIdentity"); expectedBoot != "" {
		boot, err := p.Boot(ctx, r.BaseDevice)
		if err != nil || boot != expectedBoot {
			return errors.New("HARMONY_PREPARATION_BOOT_CHANGED_OR_UNCONFIRMED")
		}
	}
	return nil
}

// A real boot nonce is required. Uptime, restart counters and process UUIDs are
// not substitutes. Stock devices may deny this read and stay unverified.
func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	out, err := p.shell(ctx, d, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("HARMONY_BOOT_IDENTITY_UNCONFIRMED")
	}
	return boot, nil
}

func (p *Provider) verifyDeviceIdentity(ctx context.Context, d contracts.Device) error {
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || !hardwareUDID.MatchString(expected) {
		return errors.New("HARMONY_CANONICAL_DEVICE_REQUIRED")
	}
	observed, err := p.hardwareIdentity(ctx, d)
	if err != nil || observed != expected {
		return errors.New("HARMONY_DEBUG_CARRIER_IDENTITY_CHANGED")
	}
	return nil
}
