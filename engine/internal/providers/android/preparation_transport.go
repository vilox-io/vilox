package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"maps"
	"strconv"
	"strings"
	"time"
)

// A preparation keeps the transport selected while planning. Reconstructing its
// carrier never resolves a reusable address or upgrades an older record.
func (p *Provider) preparationTransport(r contracts.PreparationRecord) (*lifecycleTransport, error) {
	id := providers.BindingString(r, "androidTransportId")
	number, err := strconv.ParseUint(id, 10, 64)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != id {
		return nil, errors.New("ANDROID_PREPARATION_TRANSPORT_BINDING_REQUIRED")
	}
	target := providers.BindingString(r, "debugTarget")
	if r.Kind == "wireless" && target != providers.Parameter(r, "address") {
		return nil, errors.New("ANDROID_PREPARATION_CARRIER_BINDING_REQUIRED")
	}
	kind, err := identityKind(r.BaseDevice.PlatformIdentityRef)
	if err != nil || r.BaseDevice.Platform != "android" || r.BaseDevice.Kind != kind || providers.BindingString(r, "platformIdentityRef") != r.BaseDevice.PlatformIdentityRef || target == "" || strings.ContainsAny(target, " \t\r\n") {
		return nil, errors.New("ANDROID_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	return &lifecycleTransport{provider: p, id: id, target: target, identity: r.BaseDevice.PlatformIdentityRef}, nil
}

// Reattachment and preparation continuation resolve a current carrier for the
// same hardware. ADB handles and boot cycles are not execution ownership.
func (p *Provider) verifiedPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	return p.verifiedPreparationTransportForBoot(ctx, r, "")
}

func (p *Provider) verifiedPreparationTransportForBoot(ctx context.Context, r contracts.PreparationRecord, boot string) (*lifecycleTransport, error) {
	original, err := p.preparationTransport(r)
	if err != nil {
		return nil, err
	}
	original.boot = boot
	transport := original
	if err = transport.verify(ctx); err != nil {
		selected := r.BaseDevice
		selected.DebugTarget = original.target
		transport, err = p.pinTransport(ctx, selected, boot)
		if err != nil {
			return nil, err
		}
	}
	user, err := p.currentUser(ctx, transport)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return nil, errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return transport, nil
}

func (p *Provider) cleanupPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	return p.verifiedPreparationTransport(ctx, r)
}

// Reattachment preserves the preparation's Android user as well as its hardware
// and native session. A replacement ADB handle does not replace those owners.
func (p *Provider) Reattach(ctx context.Context, d contracts.Device, r contracts.PreparationRecord) (contracts.Device, error) {
	if d.DeviceID != r.DeviceID || d.PreparationID != r.PreparationID || d.Platform != r.BaseDevice.Platform || d.Kind != r.BaseDevice.Kind || d.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || d.SessionID == "" || d.SessionID != r.CandidateDevice.SessionID {
		return d, errors.New("ANDROID_PREPARATION_CARRIER_BINDING_REQUIRED")
	}
	transport, err := p.verifiedPreparationTransport(ctx, r)
	if err != nil {
		return d, err
	}
	transport.boot = providers.BindingString(r, "androidNativeBootIdentity")
	if !bootUUID.MatchString(transport.boot) {
		return d, errors.New("ANDROID_NATIVE_LAUNCH_BOOT_REQUIRED")
	}
	d.DebugTarget = transport.target
	// Shared attachment records local readiness; closure must retain its own
	// fenced readiness until the authority commits the actual resource proof.
	d.Readiness = maps.Clone(d.Readiness)
	return p.nativeProviderOnTransport(transport).Reattach(ctx, d, r)
}

func transportBoot(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("ANDROID_BOOT_IDENTITY_UNCONFIRMED")
	}
	return boot, nil
}

func (p *Provider) closeWirelessConnection(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	if r.Kind != "wireless" {
		return "", errors.New("PREPARATION_CLOSURE_KIND_UNSUPPORTED")
	}
	transport, err := p.preparationTransport(r)
	if err != nil {
		return "", err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", err
	}
	present, err := preparationTransportPresent(raw, transport.id)
	if err != nil {
		return "", err
	}
	if present {
		// ADB's host:disconnect service addresses a serial, ignoring -t. There
		// is no atomic disconnect for this retained transport, so do not send
		// an address-level mutation after an identity check.
		return "", errors.New("ANDROID_WIRELESS_DISCONNECT_TRANSPORT_UNSUPPORTED")
	}
	return "owned-adb-transport-absent:" + transport.id, nil
}
