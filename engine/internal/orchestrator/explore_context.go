package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// Execution is a normal immutable TypeScript definition. The exploration hash
// owns admission; this definition owns precisely the author code/config/assets.
type explorationExecution struct {
	Definition workersup.Definition `json:"definition"`
	Plan       authorPlan           `json:"plan"`
}

type explorationExecutionReceipt struct {
	OperationCount int64
	InputRefs      map[string]bool
	CheckIDs       map[string]bool
}

func explorationGoal(spec contracts.ExplorationSpec) contracts.GoalSpec {
	return contracts.GoalSpec{Goal: spec.Goal, Inputs: spec.Inputs, Until: spec.Until, AllowVision: spec.AllowVision, DecisionSource: spec.DecisionSource, Web: spec.Web}
}

func explorationNavigation(goal contracts.GoalSpec) authorPlanStep {
	params := map[string]any{"goal": goal.Goal, "allowVision": goal.AllowVision}
	if goal.Inputs != nil {
		params["inputs"] = goal.Inputs
	}
	if len(goal.Until) > 0 {
		params["until"] = goal.Until
	}
	if goal.DecisionSource != "" {
		params["decisionSource"] = goal.DecisionSource
	}
	if goal.Web.URL != "" {
		params["web"] = goal.Web
	}
	return authorPlanStep{Operation: "agent.act", Params: params}
}

func (o *Orchestrator) prepareExplorationExecution(ctx context.Context, workspace string, goal contracts.GoalSpec, execution contracts.ExplorationExecutionContext) (*explorationExecution, workersup.ProjectRunConfiguration, error) {
	var policy workersup.ProjectRunConfiguration
	raw, err := json.Marshal(execution.Plan)
	if err != nil {
		return nil, policy, err
	}
	var plan authorPlan
	if err = contracts.DecodeJSON(raw, &plan); err != nil {
		return nil, policy, err
	}
	for _, steps := range [][]authorPlanStep{plan.Setup, plan.Steps, plan.Cleanup} {
		for _, step := range steps {
			if step.Operation == "agent.act" {
				return nil, policy, errors.New("EXPLORATION_CONTEXT_MODEL_OPERATION_FORBIDDEN")
			}
		}
	}
	// Caller-declared checks and the actual goal-completion checks share one
	// requirement map and are executed before publishing a reusable source.
	checks, err := recordedGoalPlan(goal, contracts.GoalResult{Status: "completed"})
	if err != nil {
		return nil, policy, err
	}
	requires := plan.Options["requires"].(map[string]any)
	for id, source := range checks.Options["requires"].(map[string]any) {
		if _, exists := requires[id]; exists {
			return nil, policy, errors.New("EXPLORATION_CHECK_ID_CONFLICT")
		}
		requires[id] = source
	}
	plan.Options["requires"] = requires
	authored := plan
	authored.Steps = append([]authorPlanStep{explorationNavigation(goal)}, checks.Steps...)
	authored.Steps = append(authored.Steps, plan.Steps...)
	source, err := compileAuthorPlan(goal.Goal, authored)
	if err != nil {
		return nil, policy, err
	}
	config := map[string]any{}
	if execution.MockScopes != nil {
		config["mockScopes"] = execution.MockScopes
	}
	definition, err := o.CollectSource(ctx, workspace, source, config, "")
	if err != nil {
		return nil, policy, err
	}
	if len(definition.Manifest) != 1 {
		return nil, policy, errors.New("EXPLORATION_REGISTRATION_MISMATCH")
	}
	if err = validateAuthorBudgets(definition); err != nil {
		return nil, policy, err
	}
	test := definition.Manifest[0]
	if _, err = networkRules(ctx, definition, test); err != nil {
		return nil, policy, err
	}
	if _, err = frozenNetworkEnvironment(definition, test); err != nil {
		return nil, policy, err
	}
	raw, err = os.ReadFile(definition.SnapshotPath)
	if err != nil {
		return nil, policy, err
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		return nil, policy, err
	}
	policy.Run, _ = definition.Config["run"].(map[string]any)
	policy.SourceGraph = snapshot.SourceGraph
	body, err := json.Marshal(policy)
	if err != nil {
		return nil, policy, err
	}
	policy.Hash, err = workersup.SnapshotHash(body)
	if err != nil {
		return nil, policy, err
	}
	// The exact snapshot options retain presence and project defaults that the
	// Go manifest projection omits; never re-read live config after execution.
	var manifest struct {
		Manifest []struct {
			Options map[string]any `json:"options"`
		} `json:"manifest"`
	}
	if err = contracts.DecodeJSON(raw, &manifest); err != nil {
		return nil, policy, err
	}
	plan.Options = manifest.Manifest[0].Options
	return &explorationExecution{Definition: definition, Plan: plan}, policy, nil
}

// Keep every consumer on the same frozen execution source, without changing the
// exploration's externally authorized identity to the inner Worker hash.
func (o *Orchestrator) attemptExecutionDefinition(ctx context.Context, workspace string, attempt contracts.Attempt) (workersup.Definition, error) {
	hash := attempt.DefinitionHash
	run, err := o.Status(ctx, workspace, attempt.RunID)
	if err != nil {
		return workersup.Definition{}, err
	}
	if run.Kind == "exploration" {
		var exploration ExplorationDefinition
		if _, err = o.Store.GetInWorkspace(ctx, "exploration_definition", hash, workspace, &exploration); err != nil {
			return workersup.Definition{}, err
		}
		if err = o.validateExplorationDefinition(workspace, hash, exploration); err != nil {
			return workersup.Definition{}, err
		}
		if exploration.Execution == nil {
			return workersup.Definition{}, errors.New("EXPLORATION_EXECUTION_CONTEXT_REQUIRED")
		}
		hash = exploration.Execution.Definition.DefinitionHash
	}
	var definition workersup.Definition
	if _, err = o.Store.GetInWorkspace(ctx, "definition", hash, workspace, &definition); err != nil {
		return definition, err
	}
	if definition.DefinitionHash != hash || definition.WorkspaceID != workspace || workersup.DefinitionIdentity(workspace, definition.SnapshotHash, definition.Config["frozenInstallArtifacts"]) != hash {
		return definition, errors.New("DEFINITION_ENVELOPE_MISMATCH")
	}
	return definition, nil
}

func (o *Orchestrator) explorationRecordedGoal(ctx context.Context, workspace string, a contracts.Attempt) (contracts.GoalResult, error) {
	rows, err := o.Store.ListOwned(ctx, "goal", workspace, a.RunID)
	if err != nil {
		return contracts.GoalResult{}, err
	}
	var result *contracts.GoalResult
	for _, raw := range rows {
		var artifact goalArtifact
		if err = contracts.DecodeJSON(raw, &artifact); err != nil {
			return contracts.GoalResult{}, err
		}
		if artifact.AttemptID != a.AttemptID {
			continue
		}
		if result != nil || artifact.OwnerID != a.RunID || artifact.HoldID != a.HoldID || artifact.Result == nil {
			return contracts.GoalResult{}, errors.New("EXPLORATION_GOAL_RESULT_INCOMPLETE")
		}
		result = artifact.Result
	}
	if result == nil {
		return contracts.GoalResult{}, errors.New("EXPLORATION_GOAL_RESULT_MISSING")
	}
	return *result, nil
}

func explorationReceipt(result map[string]any, test workersup.ManifestTest) (*explorationExecutionReceipt, error) {
	count, ok := contracts.JSONInteger(result["operationCount"])
	if !ok || count < 1 {
		return nil, errors.New("EXPLORATION_EXECUTION_RECEIPT_MISSING")
	}
	raw, err := json.Marshal(result["inputRefs"])
	if err != nil {
		return nil, err
	}
	var refs []string
	if err = contracts.DecodeJSON(raw, &refs); err != nil {
		return nil, err
	}
	receipt := &explorationExecutionReceipt{OperationCount: count, InputRefs: map[string]bool{}, CheckIDs: map[string]bool{}}
	for _, id := range refs {
		receipt.InputRefs[id] = true
	}
	for id := range test.Options.Requires {
		receipt.CheckIDs[id] = true
	}
	return receipt, nil
}

func explorationRecordedPlan(definition ExplorationDefinition, device contracts.Device, result contracts.GoalResult) (authorPlan, map[string]any, error) {
	navigation, err := recordedGoalPlan(definition.GoalSpec, result)
	if err != nil {
		return authorPlan{}, nil, err
	}
	if definition.Execution == nil {
		return navigation, map[string]any{}, nil
	}
	raw, err := json.Marshal(definition.Execution.Plan)
	if err != nil {
		return authorPlan{}, nil, err
	}
	var plan authorPlan
	if err = contracts.DecodeJSON(raw, &plan); err != nil {
		return plan, nil, err
	}
	plan.Steps = append(navigation.Steps, plan.Steps...)
	plan.Options["platforms"] = []string{device.Platform}
	plan.Options["runtimeKinds"] = []string{device.Kind}
	// Materialize the launch values used on this platform. They were applied by
	// the shared launch executor, not inferred from an observed starting page.
	apps, _ := definition.Execution.Definition.Config["app"].(map[string]any)
	platform, _ := apps[device.Platform].(map[string]any)
	for _, steps := range [][]authorPlanStep{plan.Setup, plan.Steps, plan.Cleanup} {
		for index := range steps {
			if steps[index].Operation == "backend" || steps[index].Operation == "check.backend" {
				params := maps.Clone(steps[index].Params)
				origin, _, err := selectBackendOrigin(definition.Workspace.BackendOrigins, params)
				if err != nil {
					return plan, nil, err
				}
				params["origin"] = origin
				steps[index].Params = params
			}
			if steps[index].Operation != "launch" {
				continue
			}
			params := maps.Clone(steps[index].Params)
			args := maps.Clone(object(platform, "arguments"))
			for key, value := range object(params, "arguments") {
				args[key] = value
			}
			if len(args) > 0 {
				params["arguments"] = args
			}
			if ability, ok := platform["abilityName"].(string); ok {
				params["abilityName"] = ability
			}
			steps[index].Params = params
		}
	}
	mocks, err := frozenMockScopes(definition.Execution.Definition.Config)
	return plan, mocks, err
}

func explorationNetworkEnvironment(definition ExplorationDefinition, test workersup.ManifestTest) (contracts.NetworkEnvironment, error) {
	if definition.Execution != nil {
		return frozenNetworkEnvironment(definition.Execution.Definition, test)
	}
	if definition.Workspace.NetworkEnvironment != nil {
		return *definition.Workspace.NetworkEnvironment, nil
	}
	return contracts.NetworkEnvironment{}, nil
}

func explorationNeedsNetwork(definition ExplorationDefinition) (bool, error) {
	if definition.Execution == nil {
		return false, nil
	}
	test := definition.Execution.Definition.Manifest[0]
	environment, err := explorationNetworkEnvironment(definition, test)
	return requiresNetwork(test) || test.Options.Network.Scope != "" || test.Options.Network.Environment != nil || len(environment.HostsOverrides) > 0 || len(environment.RequestHeaderOverrides) > 0, err
}

func (o *Orchestrator) executeExplorationContext(ctx context.Context, run contracts.Run, definition ExplorationDefinition, device contracts.Device, a *contracts.Attempt, workerDispatched *bool, failPreparation func(string, error)) (contracts.GoalResult, *explorationExecutionReceipt, error) {
	frozen := definition.Execution.Definition
	test := frozen.Manifest[0]
	// Engine-owned reset has the same executor and settlement requirement as a
	// normal author attempt. It remains outside the Worker's hook execution.
	if mode := test.Options.Reset[device.Platform]; mode != "" {
		if device.Capabilities["reset."+mode].Status != "available" {
			err := errors.New("DECLARED_RESET_CAPABILITY_UNAVAILABLE")
			failPreparation("reset", err)
			return contracts.GoalResult{}, nil, err
		}
		artifact := resetArtifact(o, frozen, device)
		if mode == "reinstall" && artifact == "" {
			err := errors.New("FROZEN_REINSTALL_ARTIFACT_REQUIRED")
			failPreparation("reset", err)
			return contracts.GoalResult{}, nil, err
		}
		resetCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		input, err := o.Authority.Input(resetCtx, run.WorkspaceID, a.HoldID, a.AttemptID, store.ID("baseline"), "reset", map[string]any{"mode": mode, "artifact": artifact, "app": frozenApp(frozen, device.Platform)}, "")
		cancel()
		if err != nil || input.Settlement != "settled_ok" {
			err = errors.Join(err, errors.New("EXPLORATION_RESET_NOT_SETTLED"))
			failPreparation("reset", err)
			return contracts.GoalResult{}, nil, err
		}
		a.BaselineInputID = input.InputID
	}
	if err := o.Store.Put(ctx, "attempt", a.AttemptID, run.WorkspaceID, *a); err != nil {
		return contracts.GoalResult{}, nil, err
	}
	token, err := o.Auth.Attempt(ctx, a.AttemptID, run.WorkspaceID)
	if err != nil {
		return contracts.GoalResult{}, nil, err
	}
	timeout, err := authorBudget(test.Options.TimeoutMs, "INVALID_TEST_TIMEOUT")
	if err != nil {
		return contracts.GoalResult{}, nil, err
	}
	execution, cancel := context.WithTimeout(ctx, timeout)
	o.boundAttemptExecution(a.AttemptID, execution)
	*workerDispatched = true
	value, executeErr := o.Workers.ExecuteAttempt(execution, frozen, test.TestID, a.AttemptID, a.DeviceID, token, timeout)
	cancel()
	failures, failureErr := authorFailures(value)
	a.AuthorFailures = failures
	goal, goalErr := o.explorationRecordedGoal(context.WithoutCancel(ctx), run.WorkspaceID, *a)
	switch {
	case ctx.Err() != nil:
		a.Lifecycle = "cancelled"
	case errors.Is(executeErr, workersup.ErrWorkerTimedOut):
		a.Lifecycle = "timed_out"
	case goal.Status == "no_progress":
		a.Lifecycle = "no_progress"
	case goal.Status == "interrupted" || goal.Status == "failed":
		a.Lifecycle = "input_failed"
	case executeErr != nil || failureErr != nil || len(failures) > 0:
		a.Lifecycle = "author_error"
	}
	if err = errors.Join(executeErr, failureErr, goalErr); err != nil {
		return goal, nil, err
	}
	receipt, err := explorationReceipt(value, test)
	if receipt != nil && a.BaselineInputID != "" {
		receipt.InputRefs[a.BaselineInputID] = true
	}
	return goal, receipt, err
}
