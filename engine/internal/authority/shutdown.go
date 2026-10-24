package authority

import (
	"context"
	"errors"
	"fmt"

	"dev.vilox/engine/internal/contracts"
)

// CloseIdlePreparations retires sources owned or reattached by this Engine.
// Historical, unbound preparations remain historical. Active input ownership
// is never discarded just to allow a shutdown.
func (a *Authority) CloseIdlePreparations(ctx context.Context) error {
	devices, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return err
	}
	var failures []error
	for _, raw := range devices {
		var device contracts.Device
		if err := contracts.DecodeJSON(raw, &device); err != nil {
			return err
		}
		if device.PreparationID == "" {
			continue
		}
		var record contracts.PreparationRecord
		if _, err := a.Store.Get(ctx, "preparation", device.PreparationID, &record); err != nil {
			return err
		}
		if record.State == "resources_closed" {
			continue
		}
		provider := a.providers[device.Platform]
		instance := a.studioInstance
		if owner, ok := provider.(interface{ StudioInstance() string }); ok {
			instance = owner.StudioInstance()
		}
		if record.StudioInstance != instance {
			probe, ok := provider.(interface {
				ProbeControl(context.Context, contracts.Device) error
			})
			if !ok || probe.ProbeControl(ctx, device) != nil {
				continue
			}
		}
		if device.HoldID != "" || device.ActiveInputID != "" {
			failures = append(failures, fmt.Errorf("%s: DEVICE_BUSY", device.DeviceID))
			continue
		}
		if _, err := a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, "", map[string]bool{}, nil); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", device.DeviceID, err))
		}
	}
	return errors.Join(failures...)
}

// CheckShutdown is read-only. A durable hold or unknown result may be recovered
// by the next host, but a call still owned by this host must finish first.
func (a *Authority) CheckShutdown() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.preparations) != 0 {
		return errors.New("AUTHORITY_PREPARATION_STILL_ACTIVE")
	}
	for _, calls := range a.live {
		if len(calls) != 0 {
			return errors.New("STUDIO_INPUT_PRODUCER_STILL_ACTIVE")
		}
	}
	return nil
}
