package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"strconv"
	"strings"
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
	selected := r.BaseDevice
	selected.DebugTarget = original.target
	return p.pinTransport(ctx, selected, boot)
}

func transportBoot(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil {
		return "", err
	}
	if !bootUUID.MatchString(boot) {
		return "", errors.New("invalid Android boot identity")
	}
	return boot, nil
}
