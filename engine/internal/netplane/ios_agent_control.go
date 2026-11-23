package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"reflect"
)

func sameIOSAgentControl(a, b contracts.Device) bool {
	x, y := a.IosAgentControl, b.IosAgentControl
	return a.DeviceID == b.DeviceID && a.Platform == "ios" && b.Platform == "ios" && a.Kind == "physical" && b.Kind == "physical" && a.PlatformIdentityRef == b.PlatformIdentityRef && x.ControlPreparationID != "" && x.ControlPreparationID == y.ControlPreparationID && x.WorkspaceID == y.WorkspaceID && x.NetworkSessionID == y.NetworkSessionID && x.BootstrapSHA256 == y.BootstrapSHA256 && reflect.DeepEqual(x.SourceIdentity, y.SourceIdentity) && y.State == "ready"
}
func iosAgentControlGuard(d contracts.Device) store.Doc {
	return store.Doc{Kind: "device", ID: d.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if !sameIOSAgentControl(d, current) || current.Presence.Status != "present" {
			return errors.New("IOS_AGENT_CONTROL_BINDING_CHANGED")
		}
		return nil
	}}
}
func iosAgentScopeMatches(d contracts.Device, scope contracts.NetworkCaptureAuthorityScope) bool {
	b := d.IosAgentControl
	// PacketTunnel approval belongs to Agent control. The UI Runner has an independent generation.
	return d.Platform == "ios" && d.Kind == "physical" && b.ControlPreparationID != "" && b.State == "ready" && scope.DeviceIdentity == d.PlatformIdentityRef && scope.IosAgentControl.ControlPreparationID == b.ControlPreparationID && reflect.DeepEqual(scope.IosAgentControl.SourceIdentity, b.SourceIdentity)
}

// NetworkTestDeviceScopeMatches compares either the prepared execution
// carrier or the independent, explicitly approved iPhone Agent controller.
func NetworkTestDeviceScopeMatches(s Session, d contracts.Device) bool {
	scope := s.Capture.Scope
	if isIOSPacketCapture(s) {
		return iosAgentScopeMatches(d, scope)
	}
	return scope.DeviceIdentity != "" && scope.DeviceIdentity == d.PlatformIdentityRef &&
		scope.BootIdentity != "" && scope.BootIdentity == d.BootIdentity &&
		boundConnectionGeneration(s) != "" && boundConnectionGeneration(s) == d.ConnectionGeneration
}
func (n *Netplane) iosAgentPreparation(ctx context.Context, workspace string, d contracts.Device) (contracts.PreparationRecord, []store.Doc, error) {
	b := d.IosAgentControl
	var r contracts.PreparationRecord
	if b.ControlPreparationID == "" || b.WorkspaceID != workspace || b.State != "ready" {
		return r, nil, errors.New("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	revision, err := n.DB.GetInWorkspace(ctx, "preparation", b.ControlPreparationID, workspace, &r)
	if err != nil {
		return r, nil, err
	}
	if r.Kind != "agent_control" || r.State != "completed" || r.DeviceID != d.DeviceID || !sameIOSAgentControl(r.CandidateDevice, d) {
		return r, nil, errors.New("IOS_AGENT_CONTROL_PREPARATION_CHANGED")
	}
	return r, []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: workspace, Expected: &revision, ReadOnly: true}}, nil
}
