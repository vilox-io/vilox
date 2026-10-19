package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

// Regression and exploration enter this path after all their device execution
// loops return. Live registry entries, rather than sealed historical snapshots,
// decide whether the original owner can be released.
func (o *Orchestrator) closeRunDevices(ctx context.Context, r contracts.Run, holds map[string]contracts.Hold) []contracts.ResourceClosure {
	for device, hold := range holds {
		_, networkErr := o.Net.CloseRun(ctx, device, r.RunID)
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
				if err = o.Authority.Reconcile(ctx, r.WorkspaceID, device); err != nil {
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
				return []contracts.ResourceClosure{{ResourceID: r.RunID + ":closure_write", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource receipt could not be persisted"}}
			}
			o.stopOwnedDevice(ctx, r, device)
			continue
		}
		// A released owner cannot fail later and leave manual traffic running
		// while it still owns native control. Restoration has its own receipt.
		sessions, readErr := o.Net.Sessions(ctx, r.WorkspaceID)
		if readErr != nil {
			continue
		}
		for _, session := range sessions {
			if session.DeviceID != device || session.BorrowedBy != r.RunID {
				continue
			}
			_, restoreErr := o.Net.Resume(ctx, r.WorkspaceID, session.SessionID, session.Generation, true)
			resource := contracts.ResourceClosure{ResourceID: r.RunID + ":restore:" + session.SessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "closed", ProofRef: "manual-session-restored:" + session.SessionID + ":" + session.Generation}
			if restoreErr != nil {
				resource.Status = "unresolved"
				resource.ProofRef = ""
				resource.Reason = "manual network restoration requires attention"
			}
			if writeErr := o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource); writeErr != nil {
				return []contracts.ResourceClosure{{ResourceID: r.RunID + ":restore_receipt", Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "unresolved", Reason: "manual restoration receipt could not be persisted"}}
			}
		}
	}
	rows, err := o.Store.List(ctx, "closure", r.WorkspaceID)
	if err != nil {
		return []contracts.ResourceClosure{{ResourceID: r.RunID + ":closure_inventory", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource inventory unavailable"}}
	}
	resources := []contracts.ResourceClosure{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err = json.Unmarshal(raw, &resource); err != nil {
			resources = append(resources, contracts.ResourceClosure{ResourceID: r.RunID + ":closure_integrity", Kind: "closure_inventory", OwnerScope: "run", OwnerID: r.RunID, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "resource inventory invalid"})
			break
		}
		if resource.OwnerScope == "run" && resource.OwnerID == r.RunID {
			resources = append(resources, resource)
		}
	}
	return resources
}
