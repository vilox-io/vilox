package authority

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// Background is a lifecycle operation using the primary App's frozen launch
// metadata. Other observed interactions belong to their verified capture.
func inputUsesObservedApp(operation string) bool {
	return RequiresObservation(operation) && operation != "background"
}

// The caller's primary App is part of its authored request, not proof of which
// App owns a captured interaction. Resolve only after first-admission checks;
// duplicate input IDs must keep querying the original request and result.
func authorizeInputAppScope(policy contracts.Workspace, platform, operation, requested string, observation *contracts.Observation) (string, error) {
	app := requested
	if inputUsesObservedApp(operation) {
		if observation == nil {
			return "", errors.New("OBSERVATION_REQUIRED")
		}
		app = observation.AppContext
	} else {
		if app == "" || app != policy.Apps[platform] {
			return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
		}
		if observation != nil && observation.AppContext != app {
			return "", errors.New("APP_CONTEXT_MISMATCH")
		}
	}
	if app == "" || app != policy.Apps[platform] && !containsString(policy.AllowedApps[platform], app) {
		return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	return app, nil
}
