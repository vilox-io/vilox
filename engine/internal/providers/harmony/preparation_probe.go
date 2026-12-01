package harmony

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, admit func() error) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.Status == "closed" || admit == nil {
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
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return receipt, err
	}
	if nativeSourceAppPresent(rows) {
		return receipt, errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return receipt, err
		}
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return receipt, err
	}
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
	return p.verifyDeviceIdentity(ctx, carrier)
}

func (p *Provider) ObservePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	if resource.Kind != "harmony_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || receipt.SourceResourceID != resource.ResourceID {
		return receipt, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return receipt, err
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return receipt, err
	}
	if nativeSourceAppPresent(rows) {
		return receipt, errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return receipt, err
		}
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return receipt, err
	}
	receipt.ProcessExited = true
	receipt.PlatformState = "disconnected"
	receipt.ObservedAt = store.Now()
	return receipt, nil
}

// The bound Candidate/session result proves that this launch reached its App.
func confirmedNativeSourceStartup(r contracts.PreparationRecord) error {
	d := r.CandidateDevice
	if d.DeviceID != r.DeviceID || d.Platform != "harmony" || d.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef ||
		d.PreparationID != r.PreparationID || d.SessionID == "" || d.SessionID != providers.BindingString(r, "sessionId") ||
		d.ConnectionGeneration == "" || d.ConnectionGeneration != providers.BindingString(r, "connectionGeneration") {
		return errors.New("HARMONY_NATIVE_SOURCE_STARTUP_UNCONFIRMED")
	}
	return nil
}

func (p *Provider) closeNativeSourceLauncher(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	var launcher *contracts.ResourceClosure
	for _, resource := range r.Resources {
		if resource.Kind != "native_launcher" {
			continue
		}
		if launcher != nil || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.ResourceID != r.PreparationID+":native_launcher" {
			return "", errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
		}
		copy := resource
		launcher = &copy
	}
	if launcher == nil {
		return "", errors.New("HARMONY_NATIVE_LAUNCHER_OWNER_UNCONFIRMED")
	}
	return p.PlatformProvider.ClosePreparationResource(ctx, r, *launcher)
}

func (p *Provider) nativeSourceProcessTable(ctx context.Context, carrier contracts.Device) (map[int]string, error) {
	raw, err := p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return nil, err
	}
	return completeProcessTable(raw)
}

func nativeSourceAppPresent(rows map[int]string) bool {
	for _, name := range rows {
		if name == "dev.vilox.mobile" || strings.HasPrefix(name, "dev.vilox.mobile:") {
			return true
		}
	}
	return false
}

func (p *Provider) verifyOwnedNativeSourceHello(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device, agent *providers.Agent) error {
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": r.DeviceID}, &hello); err != nil {
		return err
	}
	if err := providers.ValidateHello(hello, carrier); err != nil {
		return err
	}
	if carrier.SessionID == "" || hello.Session.SessionID != carrier.SessionID || hello.BootIdentity != carrier.BootIdentity || hello.BootIdentity != providers.BindingString(r, "bootIdentity") {
		return errors.New("HARMONY_NATIVE_SOURCE_IDENTITY_CHANGED")
	}
	return p.verifyDeviceIdentity(ctx, carrier)
}
