package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
	"time"
)

// An input's functional grant and redaction context share one workspace revision.
// Loading Keychain values happens here, before the device lane is held.
type inputScope struct {
	workspace contracts.Workspace
	privacy   *privacy.Context
	revision  int64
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
	narrowed, err := a.restrictInputPolicy(ctx, workspace, attempt, holder, current)
	return inputScope{workspace: narrowed, privacy: pc, revision: revision}, err
}
func (a *Authority) restrictInputPolicy(ctx context.Context, workspace, attempt string, holder contracts.Hold, current contracts.Workspace) (contracts.Workspace, error) {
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
	if run.CancelRequested || containsString(run.CancelledDeviceIDs, record.DeviceID) {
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
