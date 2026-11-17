package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// configurationPreparationId is written by the native configure step and
// retained by wireless Claim. Dependencies identify the immediate carrier
// predecessor; they are not a second way to guess the bootstrap source.
func captureConfigurationSource(preparation contracts.PreparationRecord) (string, error) {
	source := providers.BindingString(preparation, "configurationPreparationId")
	if source == "" || preparation.PreparationID == "" {
		return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_REQUIRED")
	}
	if preparation.Kind == "wireless" {
		if len(preparation.Dependencies) != 1 || preparation.Dependencies[0] != providers.Parameter(preparation, "sourcePreparationId") {
			return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_CHANGED")
		}
	} else if source != preparation.PreparationID {
		return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_CHANGED")
	}
	return source, nil
}

func captureNativeProcess(preparation contracts.PreparationRecord) (contracts.ResourceClosure, error) {
	kind := preparation.BaseDevice.Platform + "_native_process"
	var source contracts.ResourceClosure
	for _, resource := range preparation.Resources {
		if resource.Kind != kind {
			continue
		}
		if source.ResourceID != "" || resource.ResourceID != preparation.PreparationID+":"+kind || resource.OwnerScope != "studio" || resource.OwnerID != preparation.PreparationID || resource.DeviceID != preparation.DeviceID {
			return source, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_RESOURCE_CHANGED")
		}
		source = resource
	}
	if source.ResourceID == "" {
		return source, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_RESOURCE_REQUIRED")
	}
	return source, nil
}

// Resolve exactly one frozen bootstrap source, retaining both preparation
// revisions in the caller's transaction. The process resource is inside the
// source preparation, so that same read guard protects its current ownership.
func (n *Netplane) captureNativeSource(ctx context.Context, workspace string, device contracts.Device) (contracts.PreparationRecord, []store.Doc, error) {
	if device.Platform == "ios" && device.Kind == "physical" {
		return n.iosAgentPreparation(ctx, workspace, device)
	}
	var carrier contracts.PreparationRecord
	cr, err := n.DB.GetInWorkspace(ctx, "preparation", device.PreparationID, workspace, &carrier)
	if err != nil {
		return carrier, nil, err
	}
	if carrier.PreparationID != device.PreparationID || carrier.DeviceID != device.DeviceID || carrier.WorkspaceID != workspace ||
		carrier.BaseDevice.Platform != device.Platform || carrier.BaseDevice.Kind != device.Kind || carrier.BaseDevice.PlatformIdentityRef != device.PlatformIdentityRef ||
		carrier.CandidateDevice.BootIdentity == "" || carrier.CandidateDevice.BootIdentity != device.BootIdentity {
		return carrier, nil, errors.New("NETWORK_CAPTURE_CARRIER_PREPARATION_CHANGED")
	}
	id, err := captureConfigurationSource(carrier)
	if err != nil {
		return carrier, nil, err
	}
	guards := []store.Doc{{Kind: "preparation", ID: carrier.PreparationID, Workspace: workspace, Expected: &cr, ReadOnly: true}}
	source := carrier
	if id != carrier.PreparationID {
		var sr int64
		sr, err = n.DB.GetInWorkspace(ctx, "preparation", id, workspace, &source)
		if err != nil {
			return source, nil, err
		}
		guards = append(guards, store.Doc{Kind: "preparation", ID: id, Workspace: workspace, Expected: &sr, ReadOnly: true})
	}
	configured, err := captureConfigurationSource(source)
	if err != nil || configured != id || source.PreparationID != id || source.Kind == "wireless" || source.DeviceID != device.DeviceID || source.WorkspaceID != workspace ||
		source.BaseDevice.Platform != device.Platform || source.BaseDevice.Kind != device.Kind || source.BaseDevice.PlatformIdentityRef != device.PlatformIdentityRef ||
		source.CandidateDevice.BootIdentity != device.BootIdentity {
		return source, nil, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_PREPARATION_CHANGED")
	}
	// iOS freezes this preparation as the control carrier. Its PacketTunnel
	// source is separately bound to the installed Agent, configuration epoch
	// and extension incarnation; a Runner process is not that source.
	if device.Platform != "ios" {
		if _, err := captureNativeProcess(source); err != nil {
			return source, nil, err
		}
	}
	return source, guards, nil
}

func (n *Netplane) captureNativeOwnerGuards(ctx context.Context, workspace string, device contracts.Device, owner contracts.NativeNetworkCaptureOwner) ([]store.Doc, error) {
	source, guards, err := n.captureNativeSource(ctx, workspace, device)
	if err != nil {
		return nil, err
	}
	if owner.DeviceID != device.DeviceID || owner.PreparationID != source.PreparationID {
		return nil, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_OWNER_CHANGED")
	}
	return guards, nil
}

// This key is part of the approved scope, not a replacement connection lease.
func (n *Netplane) androidCaptureSourceKey(ctx context.Context, workspace string, device contracts.Device) (string, contracts.PreparationRecord, []store.Doc, error) {
	source, guards, err := n.captureNativeSource(ctx, workspace, device)
	if err != nil {
		return "", source, nil, err
	}
	process, err := captureNativeProcess(source)
	if err != nil || source.State != "completed" || process.Status == "closed" {
		return "", source, nil, errors.New("ANDROID_CAPTURE_NATIVE_SOURCE_NOT_READY")
	}
	if n.AndroidCapture == nil {
		return "", source, nil, errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	provider, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if !ok {
		return "", source, nil, errors.New("ANDROID_CAPTURE_SOURCE_PROOF_UNAVAILABLE")
	}
	identity, err := provider.NetworkCaptureSourceIdentity(source)
	if err != nil {
		return "", source, nil, err
	}
	return "native-capture-source:" + source.PreparationID + ":" + captureHash([]any{process.ResourceID, process.OwnerScope, process.OwnerID, identity}), source, guards, nil
}

// All Android app-capture admission consumes the one current source-key model.
// Missing keys are not upgraded from a former carrier-scoped approval.
func (n *Netplane) androidCaptureSourceGuards(ctx context.Context, s Session, device contracts.Device) ([]store.Doc, error) {
	c := s.Capture
	if device.Platform != "android" || c.Scope.Requested.Kind != "apps" || c.ScopeHash == "" || c.ScopeHash != captureHash(c.Scope) || c.Scope.WorkspaceID != s.WorkspaceID || c.Scope.SessionID != s.SessionID || c.Scope.DeviceID != s.DeviceID || device.DeviceID != s.DeviceID || device.PlatformIdentityRef != c.Scope.DeviceIdentity || device.BootIdentity != c.Scope.BootIdentity {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_SCOPE_CHANGED")
	}
	if c.Grant.ScopeHash != "" && (c.Grant.ScopeHash != c.ScopeHash || captureHash(c.Grant.Scope) != c.ScopeHash || c.Grant.ApprovedBy != sessionPrincipal(s)) {
		return nil, errors.New("NETWORK_CAPTURE_GRANT_CHANGED")
	}
	key, _, guards, err := n.androidCaptureSourceKey(ctx, s.WorkspaceID, device)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(c.Scope.ResourceKeys, key) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_APPROVAL_REQUIRED")
	}
	return guards, nil
}

type androidCaptureCarrierProof struct {
	scopeHash string
	device    contracts.Device
	guards    []store.Doc
}
type androidCaptureCarrierProofKey struct{}

// Only prospective effects qualify a live carrier. The process checks bracket
// hello without creating/replacing a Registry binding or opening a UI session.
// Admission retains the preparation revisions and checks the same carrier's
// control and lane facts atomically; monitor timestamps are not carrier identity.
func (n *Netplane) proveAndroidCaptureCarrier(ctx context.Context, s Session) (context.Context, contracts.Device, error) {
	var device contracts.Device
	_, err := n.DB.Get(ctx, "device", s.DeviceID, &device)
	if err != nil {
		return ctx, device, err
	}
	carrier, pr, err := n.androidSessionCapturePreparation(ctx, s, device)
	if err != nil {
		return ctx, device, err
	}
	guards, err := n.androidCaptureSourceGuards(ctx, s, device)
	if err != nil {
		return ctx, device, err
	}
	_, source, _, err := n.androidCaptureSourceKey(ctx, s.WorkspaceID, device)
	if err != nil {
		return ctx, device, err
	}
	provider := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if _, err = provider.VerifyNetworkCaptureSource(ctx, device, carrier, source); err != nil {
		return ctx, device, err
	}
	guards = append(guards, store.Doc{Kind: "device", ID: device.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if !sameAndroidCaptureCarrier(device, current) {
			return errors.New("ANDROID_CAPTURE_CURRENT_CARRIER_PROOF_REQUIRED")
		}
		return nil
	}}, store.Doc{Kind: "preparation", ID: carrier.PreparationID, Workspace: s.WorkspaceID, Expected: &pr, ReadOnly: true})
	proof := androidCaptureCarrierProof{scopeHash: s.Capture.ScopeHash, device: device, guards: guards}
	return context.WithValue(ctx, androidCaptureCarrierProofKey{}, proof), device, nil
}

func androidCaptureCarrierGuards(ctx context.Context, s Session, d contracts.Device) ([]store.Doc, error) {
	proof, ok := ctx.Value(androidCaptureCarrierProofKey{}).(androidCaptureCarrierProof)
	if !ok || proof.scopeHash != s.Capture.ScopeHash || !sameAndroidCaptureCarrier(proof.device, d) {
		return nil, errors.New("ANDROID_CAPTURE_CURRENT_CARRIER_PROOF_REQUIRED")
	}
	return proof.guards, nil
}

func sameAndroidCaptureCarrier(expected, current contracts.Device) bool {
	return current.DeviceID == expected.DeviceID && current.Platform == expected.Platform && current.Kind == expected.Kind &&
		current.PlatformIdentityRef == expected.PlatformIdentityRef && current.DebugTarget == expected.DebugTarget && current.BootIdentity == expected.BootIdentity &&
		current.PreparationID == expected.PreparationID && current.SessionID == expected.SessionID && current.ConnectionGeneration == expected.ConnectionGeneration &&
		current.Epoch == expected.Epoch && current.HoldID == expected.HoldID && current.NativeSequence == expected.NativeSequence && current.ActiveInputID == expected.ActiveInputID &&
		!current.Fenced && current.Presence.Status == "present" && current.Readiness["program"].Status == expected.Readiness["program"].Status &&
		current.Control.Status == expected.Control.Status && current.Control.SessionID == expected.Control.SessionID
}
