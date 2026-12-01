package android

import (
	"context"
	"errors"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func sourceProcessBirth(raw []byte, pid string) (string, error) {
	line := strings.TrimSpace(string(raw))
	end := strings.LastIndex(line, ") ")
	if !strings.HasPrefix(line, pid+" (") || end < 0 {
		return "", errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BIRTH_UNCONFIRMED")
	}
	fields := strings.Fields(line[end+2:])
	if len(fields) < 20 || !canonicalDecimal(fields[19], 64, true) {
		return "", errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_BIRTH_UNCONFIRMED")
	}
	return fields[19], nil
}

// Capture belongs to the live executor process. Stopping it is the platform
// force-stop of the prepared user's app; process exit is the end state.
func (p *Provider) TerminatePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, d contracts.Device, _ func() error) (providers.SourceTerminationReceipt, error) {
	receipt := providers.SourceTerminationReceipt{PreparationID: r.PreparationID, SourceResourceID: resource.ResourceID, DeviceID: r.DeviceID, PlatformIdentityRef: d.PlatformIdentityRef, BootIdentity: d.BootIdentity, BundleID: "dev.vilox.mobile"}
	if resource.Kind != "android_native_process" || resource.ResourceID != r.PreparationID+":android_native_process" || resource.OwnerID != r.PreparationID || resource.DeviceID != d.DeviceID {
		return receipt, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	transport, err := p.verifyProcessCarrier(ctx, r, d)
	if err != nil {
		return receipt, err
	}
	if err = p.forceStopOwnedMobile(ctx, r, transport); err != nil {
		return receipt, err
	}
	receipt.Android = &providers.AndroidCaptureSourceFacts{
		Basis:                    "force_stopped",
		StopAcknowledged:         true,
		UIDProcessesAbsent:       true,
		VPNStateAtStop:           "inactive_owned_process",
		InterfaceRetirementBasis: "owned_process_fd_release",
		VPNDisconnected:          true,
		NetworkAbsent:            true,
		InterfaceAbsent:          true,
		UserID:                   providers.BindingString(r, "androidUserId"),
	}
	receipt.ProcessExited, receipt.PlatformState = true, "disconnected"
	receipt.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return receipt, nil
}

func (p *Provider) ObservePreparationCaptureSource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, d contracts.Device, receipt providers.SourceTerminationReceipt) (providers.SourceTerminationReceipt, error) {
	if receipt.PreparationID != r.PreparationID || receipt.DeviceID != d.DeviceID || receipt.PlatformIdentityRef != d.PlatformIdentityRef || receipt.BootIdentity != d.BootIdentity || resource.Kind != "android_native_process" || resource.OwnerID != r.PreparationID {
		return receipt, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
	}
	transport, err := p.verifyProcessCarrier(ctx, r, d)
	if err != nil {
		return receipt, err
	}
	if err = p.verifyMobileProcessAbsent(ctx, transport, providers.BindingString(r, "androidUserId")); err != nil {
		return receipt, err
	}
	if receipt.Android == nil {
		receipt.Android = &providers.AndroidCaptureSourceFacts{}
	}
	receipt.Android.UIDProcessesAbsent = true
	receipt.Android.VPNDisconnected = true
	receipt.Android.NetworkAbsent = true
	receipt.Android.InterfaceAbsent = true
	receipt.ProcessExited, receipt.PlatformState = true, "disconnected"
	receipt.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return receipt, nil
}
