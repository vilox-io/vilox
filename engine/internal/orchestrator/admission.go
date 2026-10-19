package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/workersup"
	"errors"
)

func (o *Orchestrator) validateDeviceAdmission(ctx context.Context, definition workersup.Definition, devices []string) error {
	for _, id := range devices {
		d, e := o.Authority.Device(ctx, id)
		if e != nil {
			return e
		}
		selected := false
		for _, test := range definition.Manifest {
			if len(test.Options.Platforms) > 0 && !contains(test.Options.Platforms, d.Platform) {
				continue
			}
			selected = true
			if mode := test.Options.Reset[d.Platform]; mode != "" {
				cap, exists := d.Capabilities["reset."+mode]
				if !exists || cap.Status != "available" {
					return errors.New("DECLARED_RESET_CAPABILITY_UNAVAILABLE")
				}
				if mode == "reinstall" && resetArtifact(o, definition, d.Platform) == "" {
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
			if (test.Options.Network.Scope != "" || requiresNetwork(test)) && !o.Net.Configured(id) {
				return errors.New("REQUIRED_NETWORK_BINDING_NOT_CONFIGURED")
			}
		}
		if selected {
			if err := authority.RequireControl(d); err != nil {
				return err
			}
			if d.Readiness["program"].Status != "ready" {
				return errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
			}
			assets, _ := definition.Config["frozenInstallArtifacts"].(map[string]any)
			if _, exists := assets[d.Platform]; exists {
				cap, exists := d.Capabilities["install"]
				if !exists || cap.Status != "available" {
					return errors.New("DECLARED_INSTALL_CAPABILITY_UNAVAILABLE")
				}
			}
		}
	}
	return nil
}
