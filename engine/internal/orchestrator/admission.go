package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"errors"
	"maps"
)

// A Run that needs network gets its Session from the frozen intent and the
// selected device: the one manual Session on that device whose capture is ready
// for this definition. An explicit selection (internal diagnostics) wins. This
// runs before any device input; attempts only consume the result.
func (o *Orchestrator) resolveNetworkSessions(ctx context.Context, workspace, definitionHash string, app func(platform string) string, devices []string, selected map[string]string, needs map[string]bool) (map[string]string, error) {
	resolved := maps.Clone(selected)
	var listed []netplane.Session
	for _, id := range devices {
		if !needs[id] || resolved[id] != "" {
			continue
		}
		if listed == nil {
			var err error
			if listed, err = o.Net.Sessions(ctx, workspace); err != nil {
				return nil, err
			}
			if listed == nil {
				listed = []netplane.Session{}
			}
		}
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return nil, err
		}
		candidate := ""
		for _, session := range listed {
			if session.DeviceID != id || session.State != "active" || session.Owner.Kind != "manual" {
				continue
			}
			if _, err := o.Net.ValidateCaptureSelection(ctx, workspace, session.SessionID, id, definitionHash, app(device.Platform)); err != nil {
				var preparation *netplane.CapturePreparationError
				if errors.As(err, &preparation) {
					continue
				}
				return nil, err
			}
			if candidate != "" {
				return nil, errors.New("NETWORK_SESSION_AMBIGUOUS")
			}
			candidate = session.SessionID
		}
		if candidate == "" {
			return nil, errors.New("REQUIRED_NETWORK_BINDING_NOT_CONFIGURED")
		}
		if resolved == nil {
			resolved = map[string]string{}
		}
		resolved[id] = candidate
	}
	return resolved, nil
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
