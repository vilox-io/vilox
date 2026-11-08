package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// This internal scope never reopens author input. It permits the exact pinned
// App termination only after every input producer and native input has closed.
func (a *Authority) appRetirementPolicy(ctx context.Context, workspace, attempt, inputID, operation, obsID string, params map[string]any, hold contracts.Hold, device contracts.Device) (inputScope, error) {
	current, revision, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return inputScope{}, err
	}
	scope, err := a.appRetirementGrant(ctx, workspace, attempt, inputID, operation, obsID, params, hold, device)
	if err != nil {
		return inputScope{}, err
	}
	inputs, err := a.Inputs(ctx, hold.OwnerID)
	if err != nil {
		return inputScope{}, err
	}
	for _, input := range inputs {
		if input.DeviceID == device.DeviceID && pending(input) && !a.releaseResolved(ctx, input) {
			return inputScope{}, errors.New("APP_RETIREMENT_INPUT_UNCERTAIN")
		}
	}
	if device.Fenced {
		return inputScope{}, errors.New("APP_RETIREMENT_SESSION_NOT_READY")
	}
	current, err = a.restrictInputPolicy(ctx, workspace, "", hold, current, true)
	scope.workspace, scope.revision = current, revision
	return scope, err
}

func (a *Authority) appRetirementGrant(ctx context.Context, workspace, attempt, inputID, operation, obsID string, params map[string]any, hold contracts.Hold, device contracts.Device) (inputScope, error) {
	deny := errors.New("APP_RETIREMENT_SCOPE_INVALID")
	app, ok := params["app"].(string)
	if attempt != "" || operation != "terminate" || obsID != "" || !ok || app == "" || len(params) != 1 || inputID == "" || hold.OwnerKind != "run" || (hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention") || !device.Fenced && hold.Epoch != device.Epoch || hold.HoldID != device.HoldID || hold.DeviceID != device.DeviceID {
		return inputScope{}, deny
	}
	var run contracts.Run
	rr, err := a.Store.GetInWorkspace(ctx, "run", hold.OwnerID, workspace, &run)
	if err != nil || run.RunID != hold.OwnerID || run.WorkspaceID != workspace || run.DefinitionHash == "" {
		return inputScope{}, deny
	}
	var frozenApp string
	var definitionGuard store.Doc
	if run.Kind == "exploration" {
		var definition struct {
			Workspace contracts.Workspace `json:"workspaceSnapshot"`
		}
		dr, err := a.Store.GetInWorkspace(ctx, "exploration_definition", run.DefinitionHash, workspace, &definition)
		if err != nil || definition.Workspace.WorkspaceID != workspace {
			return inputScope{}, deny
		}
		frozenApp = definition.Workspace.Apps[device.Platform]
		definitionGuard = store.Doc{Kind: "exploration_definition", ID: run.DefinitionHash, Workspace: workspace, Expected: &dr, ReadOnly: true}
	} else {
		var definition struct {
			WorkspaceID string         `json:"workspaceId"`
			Config      map[string]any `json:"config"`
		}
		dr, err := a.Store.GetInWorkspace(ctx, "definition", run.DefinitionHash, workspace, &definition)
		var frozen struct {
			Apps map[string]string `json:"apps"`
		}
		raw, _ := json.Marshal(definition.Config["workspaceSnapshot"])
		if err != nil || definition.WorkspaceID != workspace || json.Unmarshal(raw, &frozen) != nil {
			return inputScope{}, deny
		}
		frozenApp = frozen.Apps[device.Platform]
		definitionGuard = store.Doc{Kind: "definition", ID: run.DefinitionHash, Workspace: workspace, Expected: &dr, ReadOnly: true}
	}
	if frozenApp != app {
		return inputScope{}, deny
	}
	guards := []store.Doc{{Kind: "run", ID: run.RunID, Workspace: workspace, Expected: &rr, ReadOnly: true}, definitionGuard}
	var plan lifecycle.AppRetirement
	pr, err := a.Store.GetInWorkspace(ctx, "app_retirement", hold.HoldID, workspace, &plan)
	if err != nil || plan.WorkspaceID != workspace || plan.RunID != run.RunID || plan.HoldID != hold.HoldID || plan.DeviceID != device.DeviceID || plan.DefinitionHash != run.DefinitionHash || plan.AppID != app || plan.InputID != inputID {
		return inputScope{}, deny
	}
	guards = append(guards, store.Doc{Kind: "app_retirement", ID: hold.HoldID, Workspace: workspace, Expected: &pr, ReadOnly: true})
	var execution contracts.ResourceClosure
	xr, err := a.Store.GetInWorkspace(ctx, "closure", hold.HoldID+":execution", workspace, &execution)
	if err != nil || execution.Kind != "device_execution" || execution.OwnerScope != "run" || execution.OwnerID != run.RunID || execution.DeviceID != device.DeviceID || !execution.Critical || execution.Status != "closed" || execution.ProofRef == "" {
		return inputScope{}, deny
	}
	guards = append(guards, store.Doc{Kind: "closure", ID: execution.ResourceID, Workspace: workspace, Expected: &xr, ReadOnly: true})
	rows, err := a.Store.RunNetworkEndpoints(ctx, workspace, run.RunID, device.DeviceID)
	if err != nil {
		return inputScope{}, err
	}
	matched := false
	for _, id := range plan.WebInputs {
		var input contracts.NativeInput
		ir, err := a.Store.GetInWorkspace(ctx, "input", id, workspace, &input)
		if err != nil || !webRetirementInput(input, plan) {
			return inputScope{}, deny
		}
		guards = append(guards, store.Doc{Kind: "input", ID: id, Workspace: workspace, Expected: &ir, ReadOnly: true})
		for _, producer := range []struct{ suffix, kind string }{{"worker", "worker_context"}, {"operations", "attempt_operations"}} {
			var closure contracts.ResourceClosure
			id := input.AttemptID + ":" + producer.suffix
			cr, err := a.Store.GetInWorkspace(ctx, "closure", id, workspace, &closure)
			if err != nil || closure.OwnerScope != "attempt" || closure.OwnerID != input.AttemptID || closure.DeviceID != device.DeviceID || closure.Kind != producer.kind || !closure.Critical || closure.Status != "closed" || closure.ProofRef == "" {
				return inputScope{}, deny
			}
			guards = append(guards, store.Doc{Kind: "closure", ID: id, Workspace: workspace, Expected: &cr, ReadOnly: true})
		}
		matched = true
	}
	for _, raw := range rows {
		var endpoint contracts.NetworkAttemptEndpoint
		if contracts.DecodeJSON(raw, &endpoint) != nil {
			return inputScope{}, deny
		}
		if endpoint.RunID != run.RunID || endpoint.DeviceID != device.DeviceID || !endpoint.Delivered || endpoint.RetirementStatus == "reclaimable" {
			continue
		}
		var current contracts.NetworkAttemptEndpoint
		er, err := a.Store.GetInWorkspace(ctx, "network_endpoint", endpoint.EndpointID, workspace, &current)
		if err != nil || current.WorkspaceID != workspace || current.RunID != run.RunID || current.DeviceID != device.DeviceID || current.DefinitionHash != run.DefinitionHash || current.AppID != app || current.ClientGeneration != hold.HoldID || current.State != "closed" || current.RetirementInputID != inputID || current.AttemptID == "" || !current.Delivered || (current.RetirementStatus != "reserved" && current.RetirementStatus != "unresolved") {
			return inputScope{}, deny
		}
		guards = append(guards, store.Doc{Kind: "network_endpoint", ID: current.EndpointID, Workspace: workspace, Expected: &er, ReadOnly: true})
		for _, proof := range []struct{ id, kind string }{{current.EndpointID, "network_endpoint"}, {current.AttemptID + ":worker", "worker_context"}, {current.AttemptID + ":operations", "attempt_operations"}} {
			var closure contracts.ResourceClosure
			cr, err := a.Store.GetInWorkspace(ctx, "closure", proof.id, workspace, &closure)
			if err != nil || closure.ResourceID != proof.id || closure.OwnerScope != "attempt" || closure.OwnerID != current.AttemptID || closure.DeviceID != device.DeviceID || closure.Kind != proof.kind || !closure.Critical || closure.Status != "closed" || closure.ProofRef == "" {
				return inputScope{}, deny
			}
			guards = append(guards, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true})
		}
		matched = true
	}
	for _, id := range plan.SourceClients {
		var source lifecycle.SourceClient
		sr, err := a.Store.GetInWorkspace(ctx, "host_route_attempt", id, workspace, &source)
		if err != nil || source.SourceID != id || source.WorkspaceID != workspace || source.RunID != run.RunID || source.DeviceID != device.DeviceID || source.SessionID != run.NetworkSessions[device.DeviceID] || source.SessionID == "" || source.DefinitionHash != run.DefinitionHash || source.AppID != app || source.ClientGeneration != hold.HoldID || source.AttemptID == "" || source.RouteID == "" || source.RouteOwnerHash == "" || source.State != "closed" || source.ProofRef == "" || source.RetirementInputID != inputID || (source.RetirementStatus != "reserved" && source.RetirementStatus != "unresolved") {
			return inputScope{}, deny
		}
		guards = append(guards, store.Doc{Kind: "host_route_attempt", ID: id, Workspace: workspace, Expected: &sr, ReadOnly: true})
		for _, proof := range []struct{ id, kind string }{{id, "host_route_attempt"}, {source.AttemptID + ":worker", "worker_context"}, {source.AttemptID + ":operations", "attempt_operations"}} {
			var closure contracts.ResourceClosure
			cr, err := a.Store.GetInWorkspace(ctx, "closure", proof.id, workspace, &closure)
			if err != nil || closure.ResourceID != proof.id || closure.OwnerScope != "attempt" || closure.OwnerID != source.AttemptID || closure.DeviceID != device.DeviceID || closure.Kind != proof.kind || !closure.Critical || closure.Status != "closed" || closure.ProofRef == "" || proof.kind == "host_route_attempt" && closure.ProofRef != source.ProofRef {
				return inputScope{}, deny
			}
			guards = append(guards, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true})
		}
		matched = true
	}
	if !matched {
		return inputScope{}, deny
	}
	return inputScope{guards: guards, run: &run}, nil
}

func webRetirementInput(input contracts.NativeInput, plan lifecycle.AppRetirement) bool {
	payload, _ := input.Payload.(map[string]any)
	app, _ := payload["app"].(string)
	web := input.Operation == "web.click" || input.Operation == "web.fill" || input.Operation == "web.scroll"
	return web && input.CertaintyMode == "verified_tool_receipt" && input.Settlement == "interrupted" && input.InputID != plan.InputID && input.AttemptID != "" && input.OwnerID == plan.RunID && input.DeviceID == plan.DeviceID && input.HoldID == plan.HoldID && app == plan.AppID
}

func (a *Authority) webReleaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	var plan lifecycle.AppRetirement
	if _, err := a.Store.Get(ctx, "app_retirement", input.HoldID, &plan); err != nil || !webRetirementInput(input, plan) || !containsString(plan.WebInputs, input.InputID) {
		return false
	}
	var closure contracts.ResourceClosure
	id := lifecycle.AppRetirementResourceID(input.HoldID)
	if _, err := a.Store.GetInWorkspace(ctx, "closure", id, plan.WorkspaceID, &closure); err != nil || closure.Kind != "managed_app_execution" || closure.OwnerScope != "run" || closure.OwnerID != input.OwnerID || closure.DeviceID != input.DeviceID || closure.Status != "closed" || closure.ProofRef != plan.InputID {
		return false
	}
	var termination contracts.NativeInput
	if _, err := a.Store.GetInWorkspace(ctx, "input", plan.InputID, plan.WorkspaceID, &termination); err != nil {
		return false
	}
	payload, _ := termination.Payload.(map[string]any)
	app, _ := payload["app"].(string)
	return termination.HoldID == plan.HoldID && termination.OwnerID == plan.RunID && termination.DeviceID == plan.DeviceID && termination.Operation == "terminate" && termination.Settlement == "settled_ok" && app == plan.AppID
}
