package orchestrator

import (
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
)

// An explicit test object replaces the complete workspace environment. Only
// the definition snapshot supplies defaults; a live workspace edit cannot
// change an admitted test's upstream routing or forwarded headers.
func frozenNetworkEnvironment(definition workersup.Definition, test workersup.ManifestTest) (contracts.NetworkEnvironment, error) {
	var environment contracts.NetworkEnvironment
	if test.Options.Network.Environment != nil {
		environment = *test.Options.Network.Environment
	} else {
		raw, err := json.Marshal(definition.Config["workspaceSnapshot"])
		if err != nil {
			return environment, err
		}
		var snapshot map[string]json.RawMessage
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			return environment, errors.New("FROZEN_NETWORK_ENVIRONMENT_INVALID")
		}
		if configured, exists := snapshot["networkEnvironment"]; exists {
			if err := contracts.Validate("NetworkEnvironment", configured); err != nil {
				return environment, err
			}
			if err := json.Unmarshal(configured, &environment); err != nil {
				return environment, err
			}
		}
	}
	if err := netplane.ValidateNetworkEnvironment(environment); err != nil {
		return environment, err
	}
	return environment, nil
}

func caseRequiresNetworkBinding(test workersup.ManifestTest, environment contracts.NetworkEnvironment) bool {
	return requiresNetwork(test) || test.Options.Network.Scope != "" || test.Options.Network.Environment != nil ||
		len(environment.HostsOverrides) > 0 || len(environment.RequestHeaderOverrides) > 0
}
