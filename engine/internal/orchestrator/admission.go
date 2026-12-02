package orchestrator

import (
	"context"
	"errors"
	"maps"

	"dev.vilox/engine/internal/workersup"
)

// A Run consumes the NetworkTestSession the caller selected
// (networkSessions[deviceId] = sessionRef), or the Engine opens one when the
// caller did not select a Session for a device that needs network. One Run
// still binds and verifies one device identity, route, CA, Mock pin and grant
// exactly once. Validation of the selected Session itself happens in
// validateDeviceAdmission before any device input.
func (o *Orchestrator) requireNetworkSessions(ctx context.Context, workspace, definitionHash string, devices []string, selected map[string]string, needs map[string]bool) (map[string]string, error) {
	result := maps.Clone(selected)
	for _, id := range devices {
		if needs[id] && result[id] == "" {
			sessionID, err := o.EnsureRunNetwork(ctx, workspace, id, definitionHash)
			if err != nil {
				return nil, err
			}
			if result == nil {
				result = map[string]string{}
			}
			result[id] = sessionID
		}
	}
	return result, nil
}

func (o *Orchestrator) validateDeviceAdmission(ctx context.Context, definition workersup.Definition, devices []string, networkSessions map[string]string) error {
	if err := o.validateProjectDevices(ctx, definition, devices); err != nil {
		return err
	}
	tests, err := selectedTests(definition)
	if err != nil {
		return err
	}
	if err := o.validateNetworkSelection(ctx, definition.WorkspaceID, devices, networkSessions); err != nil {
		return err
	}
	for _, id := range devices {
		d, e := o.Authority.Device(ctx, id)
		if e != nil {
			return e
		}
		if sessionID := networkSessions[id]; sessionID != "" {
			if _, e := o.Net.ValidateCaptureScopeSelection(ctx, definition.WorkspaceID, sessionID, id, definition.DefinitionHash, frozenApp(definition, d.Platform)); e != nil {
				return e
			}
		}
		fixtures := map[[2]string]bool{}
		for _, test := range tests {
			if !testApplies(test, d) {
				continue
			}
			if _, e := obligations(test); e != nil {
				return e
			}
			network := test.Options.Network
			requirement := [2]string{network.Transport, network.Protocol}
			if requirement != [2]string{} && !fixtures[requirement] {
				if err := o.verifyTestFixture(ctx, definition, d, network.Transport, network.Protocol); err != nil {
					return err
				}
				fixtures[requirement] = true
			}
		}
	}
	return nil
}

// Check selection identities before validating the frozen capture scope.
func (o *Orchestrator) validateNetworkSelection(ctx context.Context, workspace string, devices []string, selected map[string]string) error {
	targets := make(map[string]bool, len(devices))
	for _, id := range devices {
		targets[id] = true
	}
	sessions := make(map[string]bool, len(selected))
	for device, sessionID := range selected {
		if !targets[device] || sessionID == "" || sessions[sessionID] {
			return errors.New("NETWORK_SESSION_SELECTION_INVALID")
		}
		if err := o.Net.ValidateSessionSelection(ctx, workspace, sessionID, device); err != nil {
			return err
		}
		sessions[sessionID] = true
	}
	return nil
}
