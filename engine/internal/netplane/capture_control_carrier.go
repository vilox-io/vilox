package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
)

type captureControlDeviceKey struct{}

var errCaptureControlSourceIdentityChanged = errors.New("NETWORK_CAPTURE_CONTROL_SOURCE_IDENTITY_CHANGED")
var errCaptureControlSourceUnavailable = errors.New("NETWORK_CAPTURE_CONTROL_SOURCE_UNAVAILABLE")

// Harmony qualifies its retained native source with live hardware/boot reads
// before every capture call. An unavailable inventory is not a different source;
// an observed absence still prevents admission. Other platforms retain their
// existing inventory requirement.
func capturePresenceAllowsControlProof(d contracts.Device) bool {
	return d.Presence.Status == "present" || d.Platform == "harmony" && d.Presence.Status == "unknown"
}

// The carrier is replaceable; the source owner is not. The native result must
// still match the original plan/ledger after this same-source transport is
// selected. UI execution-session IDs are deliberately not capture identity.
func (n *Netplane) captureControlDevice(ctx context.Context, source contracts.Device) (contracts.Device, error) {
	var current contracts.Device
	if _, err := n.DB.Get(ctx, "device", source.DeviceID, &current); err != nil {
		return current, err
	}
	if source.Platform == "ios" && source.Kind == "physical" {
		if !sameIOSAgentControl(source, current) {
			return current, errCaptureControlSourceIdentityChanged
		}
		if current.Presence.Status != "present" {
			return current, errCaptureControlSourceUnavailable
		}
		return current, nil
	}
	if source.PreparationID == "" || source.BootIdentity == "" || source.PlatformIdentityRef == "" ||
		current.DeviceID != source.DeviceID || current.Platform != source.Platform || current.Kind != source.Kind || current.PlatformIdentityRef != source.PlatformIdentityRef || current.BootIdentity != source.BootIdentity || current.ConnectionGeneration == "" {
		return current, errCaptureControlSourceIdentityChanged
	}
	// Temporary inventory loss is not proof that the source identity changed.
	// It still cannot authorize control I/O, so callers must retain uncertainty.
	if !capturePresenceAllowsControlProof(current) {
		return current, errCaptureControlSourceUnavailable
	}
	if source.Platform == "android" {
		// Wireless preparation may replace the carrier preparation, never the
		// configured executor. Resolve both to the same exact source receipt.
		var preparation contracts.PreparationRecord
		if _, err := n.DB.Get(ctx, "preparation", source.PreparationID, &preparation); err != nil {
			return current, err
		}
		original, _, err := n.captureNativeSource(ctx, preparation.WorkspaceID, source)
		if err != nil {
			return current, err
		}
		selected, _, err := n.captureNativeSource(ctx, preparation.WorkspaceID, current)
		if err != nil {
			return current, err
		}
		if n.AndroidCapture == nil {
			return current, errors.New("ANDROID_CAPTURE_UNAVAILABLE")
		}
		provider, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureSourceProvider)
		if !ok {
			return current, errors.New("ANDROID_CAPTURE_SOURCE_PROOF_UNAVAILABLE")
		}
		birth, err := provider.NetworkCaptureSourceIdentity(original)
		if err != nil {
			return current, err
		}
		selectedIdentity, err := provider.NetworkCaptureSourceIdentity(selected)
		if err != nil {
			return current, err
		}
		if birth != selectedIdentity {
			return current, errCaptureControlSourceIdentityChanged
		}
	} else if current.PreparationID != source.PreparationID {
		return current, errCaptureControlSourceIdentityChanged
	}
	return current, nil
}

// A fenced iOS source retirement can outlive the Agent delivery that created
// it. The replacement controller may inspect and retire the exact persisted
// source, but it is never treated as the original controller for an unfenced
// operation. This keeps upgrade recovery distinct from replay.
func (n *Netplane) captureRetirementDevice(ctx context.Context, source contracts.Device) (contracts.Device, error) {
	var current contracts.Device
	if _, err := n.DB.Get(ctx, "device", source.DeviceID, &current); err != nil {
		return current, err
	}
	for _, device := range []contracts.Device{source, current} {
		binding := device.IosAgentControl
		if device.Platform != "ios" || device.Kind != "physical" || device.DeviceID != source.DeviceID ||
			device.PlatformIdentityRef != source.PlatformIdentityRef || binding.ControlPreparationID == "" ||
			binding.SourceIdentity.AppGroupID != source.IosAgentControl.SourceIdentity.AppGroupID || binding.State != "ready" {
			return current, errCaptureControlSourceIdentityChanged
		}
	}
	if !capturePresenceAllowsControlProof(current) {
		return current, errCaptureControlSourceUnavailable
	}
	return current, nil
}

func captureReadDevice(ctx context.Context, frozen contracts.Device) contracts.Device {
	if d, ok := ctx.Value(captureControlDeviceKey{}).(contracts.Device); ok {
		return d
	}
	return frozen
}
