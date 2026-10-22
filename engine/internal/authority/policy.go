package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"time"
)

// An input's functional grant and redaction context share one workspace revision.
// Loading Keychain values happens here, before the device lane is held.
type inputScope struct {
	workspace        contracts.Workspace
	privacy          *privacy.Context
	revision         int64
	guards           []store.Doc
	run              *contracts.Run
	attempt          *contracts.Attempt
	ownerRefreshUsed bool
	retirement       bool
}

func (a *Authority) currentPrivacy(ctx context.Context, workspace string) (contracts.Workspace, *privacy.Context, int64, error) {
	var current contracts.Workspace
	revision, err := a.Store.Get(ctx, "workspace", workspace, &current)
	if err != nil {
		return current, nil, 0, err
	}
	if current.WorkspaceID != workspace {
		return current, nil, 0, errors.New("WORKSPACE_SCOPE_MISMATCH")
	}
	pc, err := a.Privacy.ForWorkspace(current)
	return current, pc, revision, err
}

func (a *Authority) inputPolicy(ctx context.Context, workspace, attempt string, holder contracts.Hold) (inputScope, error) {
	current, pc, revision, err := a.currentPrivacy(ctx, workspace)
	if err != nil {
		return inputScope{}, err
	}
	guards := []store.Doc{}
	var runOwner *contracts.Run
	var attemptOwner *contracts.Attempt
	if holder.OwnerKind == "run" {
		var run contracts.Run
		rr, err := a.Store.GetInWorkspace(ctx, "run", holder.OwnerID, workspace, &run)
		if err != nil {
			return inputScope{}, err
		}
		guards = append(guards, store.Doc{Kind: "run", ID: holder.OwnerID, Workspace: workspace, Expected: &rr, ReadOnly: true})
		runOwner = &run
		if attempt != "" {
			var record contracts.Attempt
			ar, err := a.Store.GetInWorkspace(ctx, "attempt", attempt, workspace, &record)
			if err != nil {
				return inputScope{}, err
			}
			guards = append(guards, store.Doc{Kind: "attempt", ID: attempt, Workspace: workspace, Expected: &ar, ReadOnly: true})
			attemptOwner = &record
		}
	}
	narrowed, err := a.restrictInputPolicy(ctx, workspace, attempt, holder, current, false)
	return inputScope{workspace: narrowed, privacy: pc, revision: revision, guards: guards, run: runOwner, attempt: attemptOwner}, err
}

// Only the native effect-free admission transactions use this helper. One
// unrelated run/attempt update may refresh its CAS revision; cancellation,
// sealing, owner/scope changes and every other guard still reject admission.
func (a *Authority) commitInputAdmission(ctx context.Context, scope *inputScope, device string, docs []store.Doc, event, id string) error {
	commit := func() error {
		guard := store.Doc{Kind: "workspace", ID: scope.workspace.WorkspaceID, Workspace: scope.workspace.WorkspaceID, Expected: &scope.revision, ReadOnly: true}
		all := append([]store.Doc{guard}, scope.guards...)
		all = append(all, docs...)
		return a.Store.Batch(ctx, all, event, id, nil)
	}
	err := commit()
	if !errors.Is(err, store.ErrConflict) || scope.run == nil || scope.ownerRefreshUsed || scope.retirement {
		return err
	}
	refreshed := append([]store.Doc{}, scope.guards...)
	changed := false
	// A simultaneous privacy/holder/device change is never refreshed, even if
	// an unrelated run update also happened in the same interval.
	var current contracts.Workspace
	wr, readErr := a.Store.GetInWorkspace(ctx, "workspace", scope.workspace.WorkspaceID, scope.workspace.WorkspaceID, &current)
	if readErr != nil || wr != scope.revision {
		return err
	}
	for i, guard := range refreshed {
		var revision int64
		switch guard.Kind {
		case "run":
			var current contracts.Run
			revision, readErr = a.Store.GetInWorkspace(ctx, "run", guard.ID, guard.Workspace, &current)
			previous := scope.run
			if readErr != nil || current.RunID != previous.RunID || current.WorkspaceID != previous.WorkspaceID || current.Kind != previous.Kind || current.DefinitionHash != previous.DefinitionHash || current.SealedAt != previous.SealedAt || current.CancelRequested != previous.CancelRequested || containsString(current.CancelledDeviceIDs, device) != containsString(previous.CancelledDeviceIDs, device) {
				return err
			}
		case "attempt":
			var current contracts.Attempt
			revision, readErr = a.Store.GetInWorkspace(ctx, "attempt", guard.ID, guard.Workspace, &current)
			previous := scope.attempt
			if previous == nil || readErr != nil || current.AttemptID != previous.AttemptID || current.RunID != previous.RunID || current.DeviceID != previous.DeviceID || current.HoldID != previous.HoldID || current.EpochAtStart != previous.EpochAtStart || current.DefinitionHash != previous.DefinitionHash || current.SealedAt != previous.SealedAt {
				return err
			}
		default:
			var raw json.RawMessage
			if guard.Workspace == "" {
				revision, readErr = a.Store.Get(ctx, guard.Kind, guard.ID, &raw)
			} else {
				revision, readErr = a.Store.GetInWorkspace(ctx, guard.Kind, guard.ID, guard.Workspace, &raw)
			}
			if readErr != nil || guard.Expected == nil || revision != *guard.Expected {
				return err
			}
		}
		if guard.Expected == nil {
			return err
		}
		if revision != *guard.Expected {
			changed = true
		}
		refreshed[i].Expected = &revision
	}
	if !changed {
		return err
	}
	scope.guards, scope.ownerRefreshUsed = refreshed, true
	return commit()
}
func (a *Authority) restrictInputPolicy(ctx context.Context, workspace, attempt string, holder contracts.Hold, current contracts.Workspace, retiring bool) (contracts.Workspace, error) {
	var record contracts.Attempt
	var run contracts.Run
	if attempt == "" {
		if holder.OwnerKind != "run" {
			return current, nil
		}
		if _, e := a.Store.Get(ctx, "run", holder.OwnerID, &run); e != nil {
			return current, e
		}
		record.DefinitionHash = run.DefinitionHash
		record.DeviceID = holder.DeviceID
	} else {
		if _, e := a.Store.Get(ctx, "attempt", attempt, &record); e != nil {
			return current, e
		}
		if record.SealedAt != "" {
			return current, errors.New("ATTEMPT_SEALED")
		}
		if _, e := a.Store.Get(ctx, "run", record.RunID, &run); e != nil {
			return current, e
		}
		if holder.OwnerKind != "run" || run.RunID != holder.OwnerID || record.DeviceID != holder.DeviceID || record.HoldID != holder.HoldID {
			return current, errors.New("ATTEMPT_OWNER_MISMATCH")
		}
	}

	if run.WorkspaceID != workspace {
		return current, errors.New("FORBIDDEN")
	}
	if !retiring && (run.CancelRequested || containsString(run.CancelledDeviceIDs, record.DeviceID)) {
		return current, errors.New("ATTEMPT_CANCELLED")
	}
	if run.Kind == "exploration" {
		var frozen struct {
			Workspace contracts.Workspace `json:"workspaceSnapshot"`
		}
		if _, e := a.Store.Get(ctx, "exploration_definition", run.DefinitionHash, &frozen); e != nil {
			return current, e
		}
		current = intersectApps(current, frozen.Workspace.Apps, frozen.Workspace.AllowedApps)
		frozenRefs, _ := frozen.Workspace.Policy["secretRefs"].([]any)
		refs := []string{}
		for _, raw := range frozenRefs {
			if ref, ok := raw.(string); ok {
				refs = append(refs, ref)
			}
		}
		current.Policy = intersectSecrets(current.Policy, refs)
		return current, nil
	}
	var definition struct {
		WorkspaceID string         `json:"workspaceId"`
		Config      map[string]any `json:"config"`
	}
	if _, e := a.Store.Get(ctx, "definition", record.DefinitionHash, &definition); e != nil {
		return current, e
	}
	if definition.WorkspaceID != workspace {
		return current, errors.New("FORBIDDEN")
	}
	raw, _ := json.Marshal(definition.Config["workspaceSnapshot"])
	var frozen struct {
		Apps        map[string]string   `json:"apps"`
		AllowedApps map[string][]string `json:"allowedApps"`
		SecretRefs  []string            `json:"secretRefs"`
	}
	if json.Unmarshal(raw, &frozen) != nil || frozen.Apps == nil {
		return current, errors.New("DEFINITION_SCOPE_MISSING")
	}
	current = intersectApps(current, frozen.Apps, frozen.AllowedApps)
	current.Policy = intersectSecrets(current.Policy, frozen.SecretRefs)
	return current, nil
}

// Cancellation still denies every ordinary input. The sole exception is the
// preclaimed run-finalization terminate, after all its author producers retired.
// These read guards participate in both native-ledger commits; none of these
// facts can change between admission and dispatch without rejecting the input.
func (a *Authority) cancelledNetworkRetirement(ctx context.Context, workspace, attempt, inputID, operation, obsID string, params map[string]any, hold contracts.Hold, device contracts.Device) ([]store.Doc, error) {
	deny := errors.New("ATTEMPT_CANCELLED")
	app, ok := params["app"].(string)
	if attempt != "" || operation != "terminate" || obsID != "" || !ok || app == "" || len(params) != 1 || inputID == "" || hold.OwnerKind != "run" || hold.State != "active" || hold.Epoch != device.Epoch || hold.HoldID != device.HoldID || hold.DeviceID != device.DeviceID {
		return nil, deny
	}
	var run contracts.Run
	rr, err := a.Store.GetInWorkspace(ctx, "run", hold.OwnerID, workspace, &run)
	if err != nil || run.RunID != hold.OwnerID || run.WorkspaceID != workspace || run.DefinitionHash == "" || run.Kind == "exploration" || run.SealedAt != "" || (!run.CancelRequested && !containsString(run.CancelledDeviceIDs, device.DeviceID)) {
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
	rows, err := a.Store.List(ctx, "network_endpoint", workspace)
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
		if err != nil || current.WorkspaceID != workspace || current.RunID != run.RunID || current.DeviceID != device.DeviceID || current.DefinitionHash != run.DefinitionHash || current.AppID != app || current.ClientGeneration != hold.Epoch || current.State != "closed" || current.RetirementInputID != inputID || current.AttemptID == "" || !current.Delivered || current.RetirementStatus != "reserved" {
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

func intersectApps(current contracts.Workspace, apps map[string]string, allowed map[string][]string) contracts.Workspace {
	result := current
	result.Apps = map[string]string{}
	result.AllowedApps = map[string][]string{}
	for platform, primary := range apps {
		currentAllows := func(app string) bool {
			return app != "" && (current.Apps[platform] == app || containsString(current.AllowedApps[platform], app))
		}
		if currentAllows(primary) {
			result.Apps[platform] = primary
		}
		for _, app := range allowed[platform] {
			if currentAllows(app) {
				result.AllowedApps[platform] = append(result.AllowedApps[platform], app)
			}
		}
	}
	return result
}

func intersectSecrets(current map[string]any, frozen []string) map[string]any {
	allowed := []any{}
	refs, _ := current["secretRefs"].([]any)
	for _, raw := range refs {
		if ref, ok := raw.(string); ok && containsString(frozen, ref) {
			allowed = append(allowed, ref)
		}
	}
	policy := map[string]any{}
	for key, value := range current {
		policy[key] = value
	}
	policy["secretRefs"] = allowed
	return policy
}
func containsString(values []string, v string) bool {
	for _, value := range values {
		if value == v {
			return true
		}
	}
	return false
}
func allowsSecret(w contracts.Workspace, ref string) bool {
	values, _ := w.Policy["secretRefs"].([]any)
	for _, value := range values {
		if value == ref {
			return true
		}
	}
	return false
}

func (a *Authority) inputBudget(ctx context.Context, holder contracts.Hold, attempt, operation string) (time.Duration, error) {
	budget := a.settle
	key := "inputSettle"
	invalidCode := "INVALID_INPUT_SETTLEMENT_BUDGET"
	if operation == "install" || operation == "reset" {
		// Installation tools allow two minutes, with identity checks around the
		// effect. Manual and fixed qualification calls have no frozen run budget.
		budget = a.lifecycleSettle
		key = "lifecycleSettle"
		invalidCode = "INVALID_LIFECYCLE_SETTLEMENT_BUDGET"
	}
	definitionID := ""
	if attempt != "" {
		var record contracts.Attempt
		if _, e := a.Store.Get(ctx, "attempt", attempt, &record); e != nil {
			return 0, e
		}
		var owningRun contracts.Run
		if _, e := a.Store.Get(ctx, "run", record.RunID, &owningRun); e != nil {
			return 0, e
		}
		if owningRun.Kind == "exploration" {
			return budget, nil
		}
		definitionID = record.DefinitionHash
	} else if holder.OwnerKind == "run" {
		var run contracts.Run
		if _, e := a.Store.Get(ctx, "run", holder.OwnerID, &run); e != nil {
			return 0, e
		}
		if run.Kind == "exploration" {
			return budget, nil
		}
		definitionID = run.DefinitionHash
	}
	if definitionID == "" {
		return budget, nil
	}
	var definition struct {
		Config map[string]any `json:"config"`
	}
	if _, e := a.Store.Get(ctx, "definition", definitionID, &definition); e != nil {
		return 0, e
	}
	run, _ := definition.Config["run"].(map[string]any)
	timeouts, _ := run["timeouts"].(map[string]any)
	if declared, exists := timeouts[key]; exists {
		value, ok := declared.(string)
		if !ok {
			return 0, errors.New(invalidCode)
		}
		parsed, e := time.ParseDuration(value)
		if e != nil || parsed <= 0 || parsed > 5*time.Minute {
			return 0, errors.New(invalidCode)
		}
		budget = parsed
	}
	return budget, nil
}
