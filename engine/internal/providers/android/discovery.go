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
func (p *Provider) Discover(ctx context.Context) (providers.Discovery, error) {
	report, err := p.PlatformProvider.Discover(ctx)
	if err != nil {
		return providers.Discovery{}, err
	}
	verified := []contracts.Device{}
	for _, d := range report.Devices {
		if d.Readiness["debug"].Status == "needs_setup" {
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Code: "ANDROID_DEBUG_TARGET_NOT_READY"})
			continue
		}
		serial, err := p.hardwareIdentity(ctx, d)
		if err != nil {
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Code: "ANDROID_IDENTITY_UNCONFIRMED"})
			continue
		}
		d.PlatformIdentityRef = "android:" + serial
		// Runtime is an OS fact, independent of the carrier address.
		qemu, qerr := p.shell(ctx, d, []string{"getprop", "ro.kernel.qemu"})
		if qerr == nil {
			switch strings.TrimSpace(string(qemu)) {
			case "1":
				d.Kind = "simulator"
			case "0", "":
				d.Kind = "physical"
			default:
				d.Kind = "unknown"
			}
		} else {
			d.Kind = "unknown"
		}
		abis, aerr := p.shell(ctx, d, []string{"getprop", "ro.product.cpu.abilist"})
		if aerr == nil {
			d.Architectures = androidABIs(string(abis))
		}
		verified = append(verified, d)
	}
	report.Devices = verified
	return report, nil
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

func androidABIs(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, abi := range strings.Split(strings.TrimSpace(raw), ",") {
		switch abi {
		case "arm64-v8a", "armeabi-v7a", "armeabi", "x86", "x86_64", "riscv64":
			if !seen[abi] {
				out = append(out, abi)
				seen[abi] = true
			}
		}
	}
	return out
}
