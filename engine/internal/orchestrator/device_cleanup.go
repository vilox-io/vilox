package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"sort"
	"time"
)

// Regression and exploration enter this path after all their device execution
// loops return. Live registry entries, rather than sealed historical snapshots,
// decide whether the original owner can be released.
func (o *Orchestrator) closeRunDevices(ctx context.Context, r contracts.Run, holds map[string]contracts.Hold) []contracts.ResourceClosure {
	resources := []contracts.ResourceClosure{}
	failures := map[string]bool{}
	devices := make([]string, 0, len(holds))
	for device := range holds {
		devices = append(devices, device)
	}
	sort.Strings(devices)
	for _, device := range devices {
		hold := holds[device]
		if failure := o.closeRunDevice(ctx, r, device, hold); failure != nil {
			resources = append(resources, *failure)
			failures[failure.ResourceID] = true
		}
	}
	rows, err := o.Store.List(ctx, "closure", r.WorkspaceID)
	if err != nil {
		return append(resources, contracts.ResourceClosure{ResourceID: r.RunID + ":closure_inventory", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource inventory unavailable"})
	}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err = json.Unmarshal(raw, &resource); err != nil {
			resources = append(resources, contracts.ResourceClosure{ResourceID: r.RunID + ":closure_integrity", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource inventory invalid"})
			break
		}
		if resource.OwnerScope == "run" && resource.OwnerID == r.RunID && !failures[resource.ResourceID] {
			resources = append(resources, resource)
		}
	}
	return resources
}

func (o *Orchestrator) closeRunDevice(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) *contracts.ResourceClosure {
	leave, err := o.enterDeviceFinalization(ctx, r.WorkspaceID, r.RunID, device)
	if err != nil {
		return &contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "device finalization interrupted: " + err.Error()}
	}
	defer leave()
	_, networkErr := o.Net.CloseRun(ctx, device, r.RunID)
	if networkErr == nil {
		networkErr = o.retireNetworkClients(ctx, r, device, hold)
	}
	clear, err := o.Authority.ClosuresClearDevice(ctx, r.RunID, device)
	if err != nil || networkErr != nil {
		clear = false
	}
	released, readErr := o.Authority.Hold(ctx, hold.HoldID, r.WorkspaceID)
	if readErr != nil {
		clear = false
	}
	alreadyReleased := readErr == nil && released.State == "released"
	if clear && !alreadyReleased {
		current, readErr := o.Authority.Device(ctx, device)
		if readErr != nil || current.HoldID != hold.HoldID {
			clear = false
		} else if current.Fenced {
			if err = o.Authority.Reconcile(ctx, r.WorkspaceID, current); err != nil {
				clear = false
			}
		}
	}
	if clear && !alreadyReleased {
		if err = o.Authority.Release(ctx, r.WorkspaceID, hold.HoldID); err != nil {
			clear = false
		}
	}
	if !clear {
		resource := contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "original managed source, native input or transport is not closed"}
		if writeErr := o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource); writeErr != nil {
			return &contracts.ResourceClosure{ResourceID: r.RunID + ":closure_write", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource receipt could not be persisted"}
		}
		// This completion phase already owns the gate. Re-entering the public
		// stop path would deadlock; Authority still verifies the original hold.
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = o.Authority.StopOwned(stop, r.WorkspaceID, hold)
		return nil
	}
	// A released owner cannot fail later and leave manual traffic running
	// while it still owns native control. Restoration has its own receipt.
	sessions, readErr := o.Net.Sessions(ctx, r.WorkspaceID)
	if readErr != nil {
		return nil
	}
	for _, session := range sessions {
		if session.DeviceID != device || session.BorrowedBy != r.RunID {
			continue
		}
		_, restoreErr := o.resumeOwnedNetwork(ctx, r.WorkspaceID, session)
		resource := contracts.ResourceClosure{ResourceID: r.RunID + ":restore:" + session.SessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "closed", ProofRef: "manual-session-restored:" + session.SessionID + ":" + session.Generation}
		if restoreErr != nil {
			resource.Status = "unresolved"
			resource.ProofRef = ""
			resource.Reason = "manual network restoration requires attention"
		}
		if writeErr := o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource); writeErr != nil {
			return &contracts.ResourceClosure{ResourceID: r.RunID + ":restore_receipt", Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "unresolved", Reason: "manual restoration receipt could not be persisted"}
		}
	}
	return nil
}
