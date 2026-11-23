package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type explorationTarget struct {
	Platform    string `json:"platform"`
	RuntimeKind string `json:"runtimeKind"`
}

type ExplorationDefinition struct {
	contracts.GoalSpec
	ModelConnection        string                            `json:"modelConnection"`
	ModelConfigurations    map[string]model.Config           `json:"modelConfigurations"`
	ModelConfigurationHash string                            `json:"modelConfigurationHash"`
	Workspace              contracts.Workspace               `json:"workspaceSnapshot"`
	RunConfiguration       workersup.ProjectRunConfiguration `json:"runConfiguration"`
	Execution              *explorationExecution             `json:"execution,omitempty"`
	DeviceIDs              []string                          `json:"deviceIds"`
	DeviceTargets          map[string]explorationTarget      `json:"deviceTargets"`
	PreparedAt             string                            `json:"preparedAt,omitempty"`
}

func explorationDefinitionHash(definition ExplorationDefinition) (string, error) {
	return contracts.ExplorationDefinitionHash(definition)
}

func explorationModelHash(config model.Config) string {
	config.APIKey = ""
	raw, _ := json.Marshal(config)
	return workersup.Hash(raw)
}

func explorationModelsHash(configs map[string]model.Config) string {
	raw, _ := json.Marshal(configs)
	return workersup.Hash(raw)
}

func explorationPreparation(hash string, definition ExplorationDefinition) contracts.ExplorationPreparation {
	apps := make(map[string]string, len(definition.DeviceIDs))
	for _, id := range definition.DeviceIDs {
		if app := definition.Workspace.Apps[definition.DeviceTargets[id].Platform]; app != "" {
			apps[id] = app
		}
	}
	prepared := contracts.ExplorationPreparation{DefinitionHash: hash, WorkspaceID: definition.Workspace.WorkspaceID,
		DeviceIDs: append([]string(nil), definition.DeviceIDs...), GoalSpec: definition.GoalSpec, DeviceApps: apps,
		ModelConnection: definition.ModelConnection, RunConfigurationHash: definition.RunConfiguration.Hash, PreparedAt: definition.PreparedAt}
	if definition.Execution != nil {
		prepared.ExecutionDefinitionHash = definition.Execution.Definition.DefinitionHash
	}
	return prepared
}

func (o *Orchestrator) PrepareExploration(ctx context.Context, workspace string, devices []string, spec contracts.ExplorationSpec) (contracts.ExplorationPreparation, error) {
	if err := o.Store.DispatchError(); err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	if len(devices) == 0 {
		return contracts.ExplorationPreparation{}, errors.New("EXPLORATION_GOAL_AND_DEVICES_REQUIRED")
	}
	if err := contracts.Validate("ExplorationSpec", spec); err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	goal := explorationGoal(spec)
	devices = append([]string(nil), devices...)
	sort.Strings(devices)
	targets := make(map[string]explorationTarget, len(devices))
	for _, id := range devices {
		if _, duplicate := targets[id]; duplicate {
			return contracts.ExplorationPreparation{}, errors.New("DUPLICATE_DEVICE")
		}
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		targets[id] = explorationTarget{Platform: device.Platform, RuntimeKind: device.Kind}
	}
	w, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	configs := map[string]model.Config{}
	if o.Model != nil {
		// Configuration reads one atomic settings snapshot, without inference.
		settings, err := o.Model.Configuration(ctx, workspace)
		if err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		for capability, connectionID := range settings.Bindings {
			for _, connection := range settings.Connections {
				if connection.ConnectionID == connectionID {
					connection.APIKey = ""
					configs[capability] = connection
					break
				}
			}
		}
	} else if goal.DecisionSource != "host" {
		return contracts.ExplorationPreparation{}, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	if goal.DecisionSource != "host" && configs[model.DecideCapability].ConnectionID == "" {
		return contracts.ExplorationPreparation{}, errors.New("MODEL_CAPABILITY_NOT_CONFIGURED")
	}
	var execution *explorationExecution
	var runConfiguration workersup.ProjectRunConfiguration
	if spec.Execution != nil {
		execution, runConfiguration, err = o.prepareExplorationExecution(ctx, workspace, goal, *spec.Execution)
	} else {
		runConfiguration, err = o.Workers.ProjectRunConfiguration(ctx, workspace, w.Root)
	}
	if err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	if execution != nil {
		test := execution.Definition.Manifest[0]
		for _, target := range targets {
			if len(test.Options.Platforms) > 0 && !contains(test.Options.Platforms, target.Platform) || len(test.Options.RuntimeKinds) > 0 && !contains(test.Options.RuntimeKinds, target.RuntimeKind) {
				return contracts.ExplorationPreparation{}, errors.New("EXPLORATION_EXECUTION_TARGET_MISMATCH")
			}
		}
	}
	definition := ExplorationDefinition{GoalSpec: goal, ModelConnection: configs[model.DecideCapability].ConnectionID, ModelConfigurations: configs,
		ModelConfigurationHash: explorationModelsHash(configs), Workspace: w, RunConfiguration: runConfiguration, Execution: execution,
		DeviceIDs: devices, DeviceTargets: targets, PreparedAt: store.Now()}
	hash, err := explorationDefinitionHash(definition)
	if err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	var existing ExplorationDefinition
	_, err = o.Store.GetInWorkspace(ctx, "exploration_definition", hash, workspace, &existing)
	if err == nil {
		if err = o.validateExplorationDefinition(workspace, hash, existing); err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		return explorationPreparation(hash, existing), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return contracts.ExplorationPreparation{}, err
	}
	err = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "exploration_definition", ID: hash, Workspace: workspace, Value: definition, CreateOnly: true}}, "exploration.definition_frozen", hash, nil)
	if errors.Is(err, store.ErrConflict) {
		_, readErr := o.Store.GetInWorkspace(ctx, "exploration_definition", hash, workspace, &existing)
		if readErr != nil {
			if !errors.Is(readErr, store.ErrNotFound) {
				return contracts.ExplorationPreparation{}, readErr
			}
			return contracts.ExplorationPreparation{}, err
		}
		if err = o.validateExplorationDefinition(workspace, hash, existing); err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
			return contracts.ExplorationPreparation{}, err
		}
		return explorationPreparation(hash, existing), nil
	}
	if err != nil {
		return contracts.ExplorationPreparation{}, err
	}
	return explorationPreparation(hash, definition), nil
}

func (o *Orchestrator) validateExplorationDefinition(workspace, hash string, definition ExplorationDefinition) error {
	actual, err := explorationDefinitionHash(definition)
	if err != nil || actual != hash || definition.Workspace.WorkspaceID != workspace || definition.PreparedAt == "" || len(definition.DeviceIDs) == 0 {
		return errors.New("EXPLORATION_DEFINITION_MISMATCH")
	}
	if definition.ModelConnection != definition.ModelConfigurations[model.DecideCapability].ConnectionID || explorationModelsHash(definition.ModelConfigurations) != definition.ModelConfigurationHash {
		return errors.New("EXPLORATION_MODEL_CONFIGURATION_MISMATCH")
	}
	for _, config := range definition.ModelConfigurations {
		if config.APIKey != "" || config.WorkspaceID != workspace {
			return errors.New("EXPLORATION_MODEL_CONFIGURATION_MISMATCH")
		}
	}
	return nil
}

func (o *Orchestrator) explorationModelConfigurations(ctx context.Context, workspace string, definition ExplorationDefinition) (map[string]model.Config, error) {
	configs := map[string]model.Config{}
	if len(definition.ModelConfigurations) == 0 {
		return configs, nil
	}
	if o.Model == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	settings, err := o.Model.Configuration(ctx, workspace)
	if err != nil {
		return nil, err
	}
	for capability, frozen := range definition.ModelConfigurations {
		for _, current := range settings.Connections {
			if current.ConnectionID != frozen.ConnectionID {
				continue
			}
			if explorationModelHash(current) != explorationModelHash(frozen) {
				return nil, errors.New("EXPLORATION_MODEL_CONFIGURATION_CHANGED")
			}
			frozen.APIKey = current.APIKey
			configs[capability] = frozen
			break
		}
		if _, found := configs[capability]; !found {
			return nil, errors.New("EXPLORATION_MODEL_CONFIGURATION_CHANGED")
		}
	}
	return configs, nil
}

func (o *Orchestrator) validateExplorationAdmission(ctx context.Context, workspace, hash string, definition ExplorationDefinition, sessions map[string]string) (store.Doc, map[string]string, error) {
	current, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return store.Doc{}, nil, err
	}
	frozen := definition.Workspace
	if current.Root != frozen.Root || !reflect.DeepEqual(current.Apps, frozen.Apps) || !reflect.DeepEqual(current.AllowedApps, frozen.AllowedApps) || !reflect.DeepEqual(current.BackendOrigins, frozen.BackendOrigins) || !reflect.DeepEqual(current.NetworkEnvironment, frozen.NetworkEnvironment) {
		return store.Doc{}, nil, errors.New("EXPLORATION_WORKSPACE_SCOPE_CHANGED")
	}
	if err = o.validateNetworkSelection(ctx, workspace, definition.DeviceIDs, sessions); err != nil {
		return store.Doc{}, nil, err
	}
	for _, id := range definition.DeviceIDs {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return store.Doc{}, nil, err
		}
		if definition.DeviceTargets[id] != (explorationTarget{Platform: device.Platform, RuntimeKind: device.Kind}) {
			return store.Doc{}, nil, errors.New("EXPLORATION_DEVICE_TARGET_CHANGED")
		}
		if sessionID := sessions[id]; sessionID != "" {
			if _, err := o.Net.ValidateCaptureScopeSelection(ctx, workspace, sessionID, id, hash, frozen.Apps[device.Platform]); err != nil {
				return store.Doc{}, nil, err
			}
		}
	}
	needsNetwork, err := explorationNeedsNetwork(definition)
	if err != nil {
		return store.Doc{}, nil, err
	}
	needs := map[string]bool{}
	for _, id := range definition.DeviceIDs {
		needs[id] = needsNetwork
	}
	resolved, err := o.resolveNetworkSessions(ctx, workspace, hash, func(platform string) string { return frozen.Apps[platform] }, definition.DeviceIDs, sessions, needs)
	if err != nil {
		return store.Doc{}, nil, err
	}
	return guard, resolved, nil
}
