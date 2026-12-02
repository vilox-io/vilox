package orchestrator

import (
	"context"
	"errors"
	"sort"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (o *Orchestrator) closeRunDevices(ctx context.Context, r contracts.Run, holds map[string]contracts.Hold) error {
	devices := make([]string, 0, len(holds))
	for device := range holds {
		devices = append(devices, device)
	}
	sort.Strings(devices)
	var result error
	for _, device := range devices {
		result = errors.Join(result, o.closeRunDevice(ctx, r, device, holds[device]))
	}
	return result
}

func (o *Orchestrator) closeRunDevice(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) error {
	leave, err := o.enterDeviceFinalization(ctx, r.WorkspaceID, r.RunID, device)
	if err != nil {
		return err
	}
	defer leave()
	return o.finalizeRunDevice(ctx, r, device, hold)
}

// Stop native execution, close the run-owned network producers, restore the
// selected manual session, then release the device hold.
func (o *Orchestrator) finalizeRunDevice(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) error {
	if hold.HoldID == "" {
		return nil
	}
	current, err := o.Authority.Hold(ctx, hold.HoldID, r.WorkspaceID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if current.OwnerKind != "run" {
		return errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	var result error
	if current.State != "released" {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		result = errors.Join(result, o.Authority.StopOwned(stop, r.WorkspaceID, current))
		cancel()
	}
	if sessionID := r.NetworkSessions[device]; sessionID != "" {
		var session contracts.NetworkSession
		if _, err := o.Store.GetInWorkspace(ctx, "network_session", sessionID, r.WorkspaceID, &session); err != nil {
			result = errors.Join(result, err)
		} else if session.Owner.Kind == "run" {
			if _, err := o.Net.CloseRun(ctx, r.WorkspaceID, sessionID, device, r.RunID); err != nil {
				result = errors.Join(result, err)
			} else if _, err := o.Net.Resume(ctx, r.WorkspaceID, session); err != nil {
				result = errors.Join(result, err)
			}
		}
		d, err := o.Authority.Device(ctx, device)
		if err != nil {
			result = errors.Join(result, err)
		} else {
			result = errors.Join(result, o.Net.CloseSession(ctx, r.WorkspaceID, sessionID))
			result = errors.Join(result, o.Authority.ClearDeviceNetwork(ctx, d))
		}
	}
	if current.State != "released" {
		result = errors.Join(result, o.Authority.Release(ctx, r.WorkspaceID, hold.HoldID))
	}
	return result
}

// A later explicit cancel may finish only this run's live resources. The sealed
// report remains immutable.
func (o *Orchestrator) closeSealedRunResources(ctx context.Context, run contracts.Run) error {
	rows, err := o.Store.List(ctx, "hold", run.WorkspaceID)
	if err != nil {
		return err
	}
	var result error
	for _, raw := range rows {
		var hold contracts.Hold
		if err := contracts.DecodeJSON(raw, &hold); err != nil {
			return err
		}
		if hold.OwnerKind == "run" && hold.OwnerID == run.RunID && hold.WorkspaceID == run.WorkspaceID {
			result = errors.Join(result, o.closeRunDevice(ctx, run, hold.DeviceID, hold))
		}
	}
	return result
}
