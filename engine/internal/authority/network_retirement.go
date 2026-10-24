package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// This internal scope never reopens author input. It permits the exact pinned
// App termination only after every input producer and native input has closed.
func (a *Authority) networkRetirementPolicy(ctx context.Context, workspace, attempt, inputID, operation, obsID string, params map[string]any, hold contracts.Hold, device contracts.Device) (inputScope, error) {
	current, revision, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return inputScope{}, err
	}
	guards, err := a.networkRetirementGuards(ctx, workspace, attempt, inputID, operation, obsID, params, hold, device)
	if err != nil {
		return inputScope{}, err
	}
	inputs, err := a.Inputs(ctx, hold.OwnerID)
	if err != nil {
		return inputScope{}, err
	}
	for _, input := range inputs {
		if input.DeviceID == device.DeviceID && pending(input) && !a.releaseResolved(ctx, input) {
			return inputScope{}, errors.New("NETWORK_CLIENT_INPUT_UNCERTAIN")
		}
	}
	if device.Fenced {
		var proof contracts.JournalProof
		id := fenceRecordID(workspace, device.DeviceID)
		fr, err := a.Store.GetInWorkspace(ctx, "fence", id, workspace, &proof)
		if err != nil || contracts.ValidateJournal(proof, device) != nil {
			return inputScope{}, errors.New("NETWORK_CLIENT_FENCE_UNCONFIRMED")
		}
		for _, receipt := range proof.Entries {
			if !terminal(receipt) && !a.historicalRuntimeInputReleased(ctx, workspace, device, receipt) {
				return inputScope{}, errors.New("NATIVE_STILL_IN_FLIGHT")
			}
		}
		guards = append(guards, store.Doc{Kind: "fence", ID: id, Workspace: workspace, Expected: &fr, ReadOnly: true})
	}
	current, err = a.restrictInputPolicy(ctx, workspace, "", hold, current, true)
	return inputScope{workspace: current, revision: revision, guards: guards, retirement: true}, err
}

func (a *Authority) networkRetirementGuards(ctx context.Context, workspace, attempt, inputID, operation, obsID string, params map[string]any, hold contracts.Hold, device contracts.Device) ([]store.Doc, error) {
	deny := errors.New("NETWORK_CLIENT_RETIREMENT_SCOPE_INVALID")
	app, ok := params["app"].(string)
	if attempt != "" || operation != "terminate" || obsID != "" || !ok || app == "" || len(params) != 1 || inputID == "" || hold.OwnerKind != "run" || (hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention") || !device.Fenced && (hold.State != "active" || hold.Epoch != device.Epoch) || hold.HoldID != device.HoldID || hold.DeviceID != device.DeviceID {
		return nil, deny
	}
	var run contracts.Run
	rr, err := a.Store.GetInWorkspace(ctx, "run", hold.OwnerID, workspace, &run)
	if err != nil || run.RunID != hold.OwnerID || run.WorkspaceID != workspace || run.DefinitionHash == "" || run.Kind == "exploration" {
		return nil, deny
	}
	var definition struct {
		WorkspaceID string         `json:"workspaceId"`
		Config      map[string]any `json:"config"`
	}
	dr, err := a.Store.GetInWorkspace(ctx, "definition", run.DefinitionHash, workspace, &definition)
	var frozen struct {
		Apps map[string]string `json:"apps"`
	}
	raw, _ := json.Marshal(definition.Config["workspaceSnapshot"])
	if err != nil || definition.WorkspaceID != workspace || json.Unmarshal(raw, &frozen) != nil || frozen.Apps[device.Platform] != app {
		return nil, deny
	}
	guards := []store.Doc{{Kind: "run", ID: run.RunID, Workspace: workspace, Expected: &rr, ReadOnly: true}, {Kind: "definition", ID: run.DefinitionHash, Workspace: workspace, Expected: &dr, ReadOnly: true}}
	var execution contracts.ResourceClosure
	xr, err := a.Store.GetInWorkspace(ctx, "closure", hold.HoldID+":execution", workspace, &execution)
	if err != nil || execution.Kind != "device_execution" || execution.OwnerScope != "run" || execution.OwnerID != run.RunID || execution.DeviceID != device.DeviceID || !execution.Critical || execution.Status != "closed" || execution.ProofRef == "" {
		return nil, deny
	}
	guards = append(guards, store.Doc{Kind: "closure", ID: execution.ResourceID, Workspace: workspace, Expected: &xr, ReadOnly: true})
	rows, err := a.Store.RunNetworkEndpoints(ctx, workspace, run.RunID, device.DeviceID)
	if err != nil {
		return nil, err
	}
	matched := false
	for _, raw := range rows {
		var endpoint contracts.NetworkAttemptEndpoint
		if contracts.DecodeJSON(raw, &endpoint) != nil {
			return nil, deny
		}
		if endpoint.RunID != run.RunID || endpoint.DeviceID != device.DeviceID || !endpoint.Delivered || endpoint.RetirementStatus == "reclaimable" {
			continue
		}
		var current contracts.NetworkAttemptEndpoint
		er, err := a.Store.GetInWorkspace(ctx, "network_endpoint", endpoint.EndpointID, workspace, &current)
		if err != nil || current.WorkspaceID != workspace || current.RunID != run.RunID || current.DeviceID != device.DeviceID || current.DefinitionHash != run.DefinitionHash || current.AppID != app || current.ClientGeneration != hold.Epoch || current.State != "closed" || current.RetirementInputID != inputID || current.AttemptID == "" || !current.Delivered || (current.RetirementStatus != "reserved" && current.RetirementStatus != "unresolved") {
			return nil, deny
		}
		guards = append(guards, store.Doc{Kind: "network_endpoint", ID: current.EndpointID, Workspace: workspace, Expected: &er, ReadOnly: true})
		for _, proof := range []struct{ id, kind string }{{current.EndpointID, "network_endpoint"}, {current.AttemptID + ":worker", "worker_process"}, {current.AttemptID + ":operations", "attempt_operations"}} {
			var closure contracts.ResourceClosure
			cr, err := a.Store.GetInWorkspace(ctx, "closure", proof.id, workspace, &closure)
			if err != nil || closure.ResourceID != proof.id || closure.OwnerScope != "attempt" || closure.OwnerID != current.AttemptID || closure.DeviceID != device.DeviceID || closure.Kind != proof.kind || !closure.Critical || closure.Status != "closed" || closure.ProofRef == "" {
				return nil, deny
			}
			guards = append(guards, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true})
		}
		matched = true
	}
	if !matched {
		return nil, deny
	}
	return guards, nil
}
