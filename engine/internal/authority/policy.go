package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Input grants and workspace configuration share one revision before admission.
type inputScope struct {
	management *contracts.AppOperation
	workspace  contracts.Workspace
}

func (a *Authority) workspaceSnapshot(ctx context.Context, workspace string) (contracts.Workspace, int64, error) {
	var current contracts.Workspace
	revision, err := a.Store.Get(ctx, "workspace", workspace, &current)
	if err != nil {
		return current, 0, err
	}
	if current.WorkspaceID != workspace {
		return current, 0, errors.New("WORKSPACE_SCOPE_MISMATCH")
	}
	return current, revision, nil
}

func (a *Authority) inputPolicy(ctx context.Context, workspace, attempt string, holder contracts.Hold) (inputScope, error) {
	current, _, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return inputScope{}, err
	}
	narrowed, err := a.restrictInputPolicy(ctx, workspace, attempt, holder, current)
	return inputScope{workspace: narrowed}, err
}

func (a *Authority) commitInputAdmission(ctx context.Context, docs []store.Doc, event, id string) error {
	return a.Store.Batch(ctx, docs, event, id, nil)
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
		if holder.OwnerKind != "run" {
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
		current.Policy = frozen.Workspace.Policy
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
		Policy      map[string]any      `json:"policy"`
	}
	if json.Unmarshal(raw, &frozen) != nil || frozen.Apps == nil {
		return current, errors.New("DEFINITION_SCOPE_MISSING")
	}
	current = intersectApps(current, frozen.Apps, frozen.AllowedApps)
	if frozen.Policy != nil {
		current.Policy = frozen.Policy
	}
	return current, nil
}

func intersectApps(current contracts.Workspace, apps map[string]string, allowed map[string][]string) contracts.Workspace {
	result := current
	result.Apps = map[string]string{}
	result.AllowedApps = map[string][]string{}
	handled := map[string]bool{}
	for key, primary := range apps {
		platform, kind, qualified := strings.Cut(key, ":")
		if !qualified {
			platform = key
		}
		currentApp := current.Apps[key]
		if qualified {
			currentApp = contracts.AppID(current.Apps, platform, kind)
		}
		currentAllows := func(app string) bool {
			return app != "" && (currentApp == app || containsString(current.AllowedApps[platform], app))
		}
		if currentAllows(primary) {
			result.Apps[key] = primary
		}
		if !handled[platform] {
			for _, app := range allowed[platform] {
				if currentAllows(app) {
					result.AllowedApps[platform] = append(result.AllowedApps[platform], app)
				}
			}
			handled[platform] = true
		}
	}
	return result
}

func containsString(values []string, v string) bool {
	for _, value := range values {
		if value == v {
			return true
		}
	}
	return false
}

// Raw Act's explicit device lifecycle budget replaces the generic settlement
// timeout. JSONInteger accepts the transport's numeric representations without
// losing precision; only Go duration overflow adds a bound beyond its schema.
func actInputBudget(params map[string]any) (time.Duration, error) {
	if contracts.Validate("input:act", params) != nil {
		return 0, errors.New("INVALID_INPUT_PARAMETERS")
	}
	milliseconds, ok := contracts.JSONInteger(params["timeoutMs"])
	if !ok || milliseconds > int64((1<<63-1)/time.Millisecond) {
		return 0, errors.New("INVALID_INPUT_PARAMETERS")
	}
	return time.Duration(milliseconds) * time.Millisecond, nil
}

func (a *Authority) inputBudget(ctx context.Context, holder contracts.Hold, attempt, operation string) (time.Duration, error) {
	if deadline, bounded := ctx.Deadline(); bounded {
		if remaining := time.Until(deadline); remaining > 0 {
			return remaining, nil
		}
		return 0, context.DeadlineExceeded
	}
	budget := a.settle
	key := ""
	invalidCode := "INVALID_INPUT_SETTLEMENT_BUDGET"
	if operation == "install" || operation == "reset" {
		// Installation tools allow two minutes, with identity checks around the
		// effect. Manual and fixed qualification calls have no frozen run budget.
		budget = a.lifecycleSettle
		key = "lifecycleSettle"
		invalidCode = "INVALID_LIFECYCLE_SETTLEMENT_BUDGET"
	}
	if key == "" {
		return budget, nil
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
		if e != nil || parsed <= 0 {
			return 0, errors.New(invalidCode)
		}
		budget = parsed
	}
	return budget, nil
}
