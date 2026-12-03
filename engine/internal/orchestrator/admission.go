package orchestrator

import (
	"context"

	"dev.vilox/engine/internal/workersup"
)

// A Run borrows the device's long-lived NetworkTestSession when it needs
// network. One Run still binds and verifies one device identity, route, CA,
// Mock pin and grant exactly once before any device input.
func (o *Orchestrator) requireNetworkSessions(ctx context.Context, workspace, definitionHash string, devices []string, needs map[string]bool) (map[string]string, error) {
	result := map[string]string{}
	for _, id := range devices {
		if needs[id] {
			if _, err := o.startExecution(ctx, workspace, id); err != nil {
				return nil, err
			}
			sessionID, err := o.EnsureRunNetwork(ctx, workspace, id, definitionHash)
			if err != nil {
				return nil, err
			}
			result[id] = sessionID
		}
	}
	return result, nil
}

func (o *Orchestrator) validateDeviceAdmission(ctx context.Context, definition workersup.Definition, devices []string) error {
	if err := o.validateProjectDevices(ctx, definition, devices); err != nil {
		return err
	}
	tests, err := selectedTests(definition, nil)
	if err != nil {
		return err
	}
	for _, id := range devices {
		d, e := o.Authority.Device(ctx, id)
		if e != nil {
			return e
		}
		for _, test := range tests {
			if !testApplies(test, d) {
				continue
			}
			if _, e := obligations(test); e != nil {
				return e
			}
		}
	}
	return nil
}
