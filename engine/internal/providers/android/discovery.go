package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
)

var hardwareSerial = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var bootUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (p *Provider) hardwareIdentity(ctx context.Context, d contracts.Device) (string, error) {
	out, err := p.shell(ctx, d, []string{"getprop", "ro.serialno"})
	serial := strings.TrimSpace(string(out))
	if err != nil || !hardwareSerial.MatchString(serial) || strings.EqualFold(serial, "unknown") || strings.EqualFold(serial, "null") || strings.EqualFold(serial, "none") {
		return "", errors.New("ANDROID_HARDWARE_SERIAL_UNCONFIRMED")
	}
	return serial, nil
}

// ADB USB serials and IP endpoints are carriers. ro.serialno anchors both to
// one hardware row; an unavailable property is not replaced by the endpoint.
func (p *Provider) Discover(ctx context.Context) ([]contracts.Device, error) {
	devices, err := p.PlatformProvider.Discover(ctx)
	if err != nil {
		return nil, err
	}
	for i := range devices {
		serial, err := p.hardwareIdentity(ctx, devices[i])
		if err != nil {
			return nil, err
		}
		devices[i].PlatformIdentityRef = "android:" + serial
	}
	return devices, nil
}

func (p *Provider) verifyDeviceIdentity(ctx context.Context, d contracts.Device) error {
	serial, err := p.hardwareIdentity(ctx, d)
	if err != nil || d.Platform != "android" || d.PlatformIdentityRef != "android:"+serial {
		return errors.New("ANDROID_DEBUG_CARRIER_IDENTITY_CHANGED")
	}
	return nil
}

func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	out, err := p.shell(ctx, d, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("ANDROID_BOOT_IDENTITY_UNCONFIRMED")
	}
	return boot, nil
}

func (p *Provider) verifyPreparationIdentity(ctx context.Context, r contracts.PreparationRecord) error {
	serial := providers.BindingString(r, "androidSerial")
	if !hardwareSerial.MatchString(serial) || r.BaseDevice.PlatformIdentityRef != "android:"+serial {
		return errors.New("ANDROID_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	if err := p.verifyDeviceIdentity(ctx, r.BaseDevice); err != nil {
		return err
	}
	boot := providers.BindingString(r, "androidBootIdentity")
	observed, err := p.Boot(ctx, r.BaseDevice)
	if err != nil || boot == "" || observed != boot {
		return errors.New("ANDROID_PREPARATION_BOOT_CHANGED_OR_UNCONFIRMED")
	}
	user, err := p.currentUser(ctx, r.BaseDevice)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
