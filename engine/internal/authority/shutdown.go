package authority

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// CloseIdlePreparations retires sources owned or reattached by this Engine.
// Historical, unbound preparations remain historical. A fenced owner without
// live work may keep its unresolved outcome/hold while its executor is closed.
// Closing that producer must never become a successful-input/release proof.
func (a *Authority) CloseIdlePreparations(ctx context.Context) error {
	if err := a.CheckShutdown(); err != nil {
		return err
	}
	devices, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return err
	}
	// Remote cleanup is best effort; the host still owes its own producer
	// joins and the final durable inventory. Share one lifecycle budget across
	// the remote attempts, reserving half of any shorter shutdown window.
	remoteBudget := a.lifecycleSettle
	if deadline, ok := ctx.Deadline(); ok {
		remoteBudget = min(remoteBudget, time.Until(deadline)/2)
	}
	remote, cancelRemote := context.WithTimeout(ctx, remoteBudget)
	defer cancelRemote()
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
			if !ok || probe.ProbeControl(remote, device) != nil {
				continue
			}
		}
		if device.ActiveInputID != "" || device.HoldID != "" && !device.Fenced {
			failures = append(failures, fmt.Errorf("%s: DEVICE_BUSY", device.DeviceID))
			continue
		}
		ownerHold := device.HoldID
		if ownerHold != "" {
			// Setup effects and the current input hold may belong to different
			// workspaces; shutdown owns the attached producer, not either hold.
			var hold contracts.Hold
			_, err := a.Store.Get(ctx, "hold", ownerHold, &hold)
			if err != nil || hold.HoldID != ownerHold || hold.DeviceID != device.DeviceID || hold.WorkspaceID == "" || hold.OwnerID == "" || (hold.OwnerKind != "run" && hold.OwnerKind != "manual") {
				failures = append(failures, fmt.Errorf("%s: PREPARATION_OWNER_UNCONFIRMED", device.DeviceID))
				continue
			}
		}
		owner := preparationClosure{holdID: ownerHold, retainBinding: ownerHold != ""}
		if _, err := a.closePreparation(remote, record.WorkspaceID, record.PreparationID, owner, map[string]bool{}, nil); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", device.DeviceID, err))
			// A remote capture can remain unresolved across an Engine update.
			// Its Mobile source and remote obligations stay owned; the departing
			// host still joins its own control clients and launcher processes.
			owner.hostOnly, owner.retainBinding = true, true
			if _, hostErr := a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, owner, map[string]bool{}, nil); hostErr != nil {
				failures = append(failures, fmt.Errorf("%s: %w", device.DeviceID, hostErr))
			}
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

// A parked run can carry its original device reservation to the next Engine.
// The reservation stays unresolved. Its fence and separate execution closure
// must already prevent further work from this host.
func (a *Authority) CanRetainParkedRunHold(ctx context.Context, run contracts.Run, resource contracts.ResourceClosure) (bool, error) {
	if !contracts.RunParkedForEngineStop(run) || resource.Kind != "device_hold" || resource.OwnerScope != "run" ||
		resource.OwnerID != run.RunID || resource.Status != "unresolved" || !containsString(run.DeviceIDs, resource.DeviceID) {
		return false, nil
	}
	hold, err := a.Hold(ctx, resource.ResourceID, run.WorkspaceID)
	if err != nil {
		return false, err
	}
	if hold.HoldID != resource.ResourceID || hold.OwnerKind != "run" || hold.WorkspaceID != run.WorkspaceID || hold.OwnerID != run.RunID ||
		hold.DeviceID != resource.DeviceID || hold.SessionID == "" || (hold.State != "active" && hold.State != "needs_attention" && hold.State != "offline_hold") {
		return false, nil
	}
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		return false, err
	}
	if !d.Fenced || d.HoldID != hold.HoldID || d.SessionID != hold.SessionID || d.Epoch != hold.Epoch {
		return false, nil
	}
	if d.ActiveInputID != "" {
		var input contracts.NativeInput
		if _, err = a.Store.GetInWorkspace(ctx, "input", d.ActiveInputID, run.WorkspaceID, &input); err != nil {
			return false, err
		}
		if input.InputID != d.ActiveInputID || input.HoldID != hold.HoldID || input.OwnerID != run.RunID || input.DeviceID != hold.DeviceID ||
			input.SessionID != hold.SessionID || input.Epoch != hold.Epoch || input.FinishedAt == "" || pending(input) {
			return false, nil
		}
	}
	return a.RunDeviceExecutionClosed(ctx, hold)
}
