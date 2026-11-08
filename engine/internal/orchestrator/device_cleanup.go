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
	return o.finalizeRunDevice(ctx, r, device, hold)
}

// The caller owns the run/device completion gate. Journal settlement, App
// retirement and owner release stay ordered under that same gate in recovery.
func (o *Orchestrator) finalizeRunDevice(ctx context.Context, r contracts.Run, device string, hold contracts.Hold) *contracts.ResourceClosure {
	released, err := o.Authority.Hold(ctx, hold.HoldID, r.WorkspaceID)
	if err != nil {
		return &contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "original device holder unavailable"}
	}
	if released.OwnerID != r.RunID || released.DeviceID != device || released.OwnerKind != "run" {
		return &contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "device holder scope changed"}
	}
	if released.State != "released" {
		networkErr := error(nil)
		sessionID := r.NetworkSessions[device]
		if sessionID != "" {
			var selected contracts.NetworkSession
			if _, readErr := o.Store.GetInWorkspace(ctx, "network_session", sessionID, r.WorkspaceID, &selected); readErr != nil {
				networkErr = readErr
			} else if selected.Owner.Kind == "run" && selected.Owner.RunID == r.RunID {
				// Only the run that successfully borrowed a session may close its
				// bindings. A failed borrow or another task's borrower is read-only
				// state for this device lane.
				_, networkErr = o.Net.CloseRun(ctx, r.WorkspaceID, sessionID, device, r.RunID)
			}
		}
		if networkErr == nil {
			current, err := o.Authority.Device(ctx, device)
			if err != nil {
				networkErr = err
			} else if current.Fenced && current.HoldID == hold.HoldID {
				_, networkErr = o.resetOwnedRunDevice(ctx, r, released)
			}
		}
		if networkErr == nil {
			networkErr = o.retireRunApp(ctx, r, device, hold)
		}
		clear, err := o.Authority.ClosuresClearDevice(ctx, r.RunID, device)
		if err != nil || networkErr != nil {
			clear = false
		}
		if clear {
			current, readErr := o.Authority.Device(ctx, device)
			if readErr != nil || current.HoldID != hold.HoldID {
				clear = false
			} else if current.Fenced {
				if _, err = o.resetOwnedRunDevice(ctx, r, released); err != nil {
					clear = false
				}
			}
		}
		if clear {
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
	}

	// A released owner cannot fail later and leave manual traffic running
	// while it still owns native control. Restoration has its own receipt.
	sessionID := r.NetworkSessions[device]
	if sessionID == "" {
		return nil
	}
	var session contracts.NetworkSession
	if _, err := o.Store.GetInWorkspace(ctx, "network_session", sessionID, r.WorkspaceID, &session); err != nil {
		return &contracts.ResourceClosure{ResourceID: r.RunID + ":restore:" + sessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "unresolved", Reason: "selected network session unavailable for restoration"}
	}
	if session.DeviceID != device {
		return &contracts.ResourceClosure{ResourceID: r.RunID + ":restore:" + sessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "unresolved", Reason: "selected network session device identity changed"}
	}
	if session.Owner.Kind != "run" || session.Owner.RunID != r.RunID {
		// This run never owned the selected session (or it was borrowed by
		// another run). Do not close or restore another task's network state.
		return nil
	}
	restored, restoreErr := o.restoreOwnedNetwork(ctx, r.WorkspaceID, session)
	resource := contracts.ResourceClosure{ResourceID: r.RunID + ":restore:" + session.SessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "closed", ProofRef: "manual-session-restored:" + restored.SessionID + ":" + restored.Generation}
	if restoreErr == nil && restored.State == "ended" {
		// A retired listener can prove restoration of the original environment,
		// but cannot restart the old manual client's endpoint.
		resource.ProofRef = "manual-network-environment-restored:" + restored.SessionID + ":" + restored.Generation
	}
	if restoreErr != nil {
		resource.Status = "unresolved"
		resource.ProofRef = ""
		resource.Reason = "manual network restoration requires attention"
	}
	if writeErr := o.Store.Put(ctx, "closure", resource.ResourceID, r.WorkspaceID, resource); writeErr != nil {
		return &contracts.ResourceClosure{ResourceID: r.RunID + ":restore_receipt", Kind: "manual_network_restore", OwnerScope: "run", OwnerID: r.RunID, DeviceID: device, RequiredForVerdict: true, Status: "unresolved", Reason: "manual restoration receipt could not be persisted"}
	}
	return nil
}
