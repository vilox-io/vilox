package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"errors"
)

func (o *Orchestrator) validateDeviceAdmission(ctx context.Context, definition workersup.Definition, devices []string, networkSessions map[string]string) error {
	tests, err := selectedTests(definition)
	if err != nil {
		return err
	}
	if err := o.validateNetworkSelection(definition.WorkspaceID, devices, networkSessions); err != nil {
		return err
	}
	for _, id := range devices {
		d, e := o.Authority.Device(ctx, id)
		if e != nil {
			return e
		}
		selected := false
		for _, test := range tests {
			if !testApplies(test, d) {
				continue
			}
			selected = true
			if mode := test.Options.Reset[d.Platform]; mode != "" {
				cap, exists := d.Capabilities["reset."+mode]
				if !exists || cap.Status != "available" {
					return errors.New("DECLARED_RESET_CAPABILITY_UNAVAILABLE")
				}
				if mode == "reinstall" && resetArtifact(o, definition, d) == "" {
					return errors.New("FROZEN_REINSTALL_ARTIFACT_REQUIRED")
				}
			}
			obligations, e := obligations(test)
			if e != nil {
				return e
			}
			for _, obligation := range obligations {
				if obligation.Source == "ui" || obligation.Source == "visual" {
					cap, exists := d.Capabilities["observe"]
					if !exists || cap.Status != "available" {
						return errors.New("OBSERVATION_CAPABILITY_UNAVAILABLE")
					}
				}
			}
			if (test.Options.Network.Scope != "" || requiresNetwork(test)) && !o.Net.Configured(definition.WorkspaceID, networkSessions[id], id) {
				return errors.New("REQUIRED_NETWORK_BINDING_NOT_CONFIGURED")
			}
		}
		if selected {
			if d, e = o.Authority.ConfirmControl(ctx, d); e != nil {
				return e
			}
			if d.Readiness["program"].Status != "ready" {
				return errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
			}
			artifact, err := contracts.InstallArtifactFor(definition.Config, d)
			if err != nil {
				return err
			}
			if artifact != nil {
				cap, exists := d.Capabilities["install"]
				if !exists || cap.Status != "available" {
					return errors.New("DECLARED_INSTALL_CAPABILITY_UNAVAILABLE")
				}
			}
		}
	}
	return nil
}

func (o *Orchestrator) validateNetworkSelection(workspace string, devices []string, selected map[string]string) error {
	targets := make(map[string]bool, len(devices))
	for _, id := range devices {
		targets[id] = true
	}
	sessions := make(map[string]bool, len(selected))
	for device, sessionID := range selected {
		if !targets[device] || sessionID == "" || sessions[sessionID] || !o.Net.Configured(workspace, sessionID, device) {
			return errors.New("NETWORK_SESSION_SELECTION_INVALID")
		}
		sessions[sessionID] = true
	}
	return nil
}
