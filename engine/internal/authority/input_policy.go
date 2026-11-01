package authority

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
	"errors"
)

// Lifecycle metadata belongs to the primary App. Native captures and DOM
// context anchors supply the actual App for captured interactions.
func inputUsesCapturedApp(operation string) bool {
	return RequiresObservation(operation) && operation != "background" || webview.IsInput(operation)
}

// The caller's primary App is part of its authored request, not proof of which
// App owns a captured interaction. Resolve only after first-admission checks;
// duplicate input IDs must keep querying the original request and result.
func authorizeInputAppScope(policy contracts.Workspace, platform, operation, requested string, capturedApp string) (string, error) {
	app := requested
	if operation == "act" {
		// Act explicitly names the already-authorized App. It does not borrow
		// the primary App's authority for another foreground application.
		if capturedApp != "" && capturedApp != app {
			return "", errors.New("APP_CONTEXT_MISMATCH")
		}
	} else if inputUsesCapturedApp(operation) {
		app = capturedApp
	} else {
		if app == "" || app != policy.Apps[platform] {
			return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
		}
		if capturedApp != "" && capturedApp != app {
			return "", errors.New("APP_CONTEXT_MISMATCH")
		}
	}
	if app == "" || app != policy.Apps[platform] && !containsString(policy.AllowedApps[platform], app) {
		return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	return app, nil
}
