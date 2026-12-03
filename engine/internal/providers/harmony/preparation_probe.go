package harmony

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, admit func() error) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.Status == "closed" || admit == nil {
		return providers.SourceTerminationReceipt{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	receipt := providers.SourceTerminationReceipt{PreparationID: r.PreparationID, SourceResourceID: resource.ResourceID, DeviceID: r.DeviceID,
		PlatformIdentityRef: carrier.PlatformIdentityRef, BootIdentity: carrier.BootIdentity, BundleID: "dev.vilox.mobile"}
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return receipt, err
	}
	if err := admit(); err != nil {
		return receipt, err
	}
	out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
	if err != nil && !terminateReceiptComplete(out) {
		return receipt, err
	}
	receipt.StopOutput = string(out)
	receipt.ProcessExited = true
	receipt.PlatformState = "disconnected"
	receipt.ObservedAt = store.Now()
	return receipt, nil
}

func (p *Provider) validateOwnedNativeSource(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) error {
	if providers.BindingString(r, "harmonyRunnerBundle") != "dev.vilox.mobile" {
		return errors.New("HARMONY_CURRENT_MOBILE_INSTALLATION_BINDING_REQUIRED")
	}
	expected := providers.BindingString(r, "harmonyUDID")
	if !hardwareUDID.MatchString(expected) || carrier.PlatformIdentityRef != "harmony:"+expected {
		return errors.New("HARMONY_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	return validateDeviceIdentity(carrier)
}

func (p *Provider) closeNativeSourceLauncher(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	var launcher *contracts.ResourceClosure
	for _, resource := range r.Resources {
		if resource.Kind != "native_launcher" {
			continue
		}
		if launcher != nil || resource.ResourceID != r.PreparationID+":native_launcher" {
			return "", errors.New("HARMONY_NATIVE_LAUNCHER_BINDING_REQUIRED")
		}
		copy := resource
		launcher = &copy
	}
	if launcher == nil {
		return "", errors.New("HARMONY_NATIVE_LAUNCHER_BINDING_REQUIRED")
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, *launcher)
}
