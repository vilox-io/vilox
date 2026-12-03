package authority

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"errors"
)

// Lifecycle metadata belongs to the primary App. Native captures and DOM
// context anchors supply the actual App for captured interactions.
func inputUsesCapturedApp(operation string) bool {
	return RequiresObservation(operation) && operation != "background" || webview.IsInput(operation)
}

func systemDialogsAccepted(policy contracts.Workspace) bool {
	value, ok := policy.Policy["systemDialogs"].(string)
	return !ok || value != "manual"
}

func systemDialogInputAllowed(policy contracts.Workspace, platform, operation, app string) bool {
	return (operation == "act" || operation == "native.action" || operation == "tap") &&
		systemDialogsAccepted(policy) && containsString(providers.SystemDialogApps(platform), app)
}

func systemDialogActionAllowed(params map[string]any) bool {
	action, _ := params["action"].(map[string]any)
	kind, _ := action["kind"].(string)
	return kind == "tap"
}

// The caller's primary App is part of its authored request, not proof of which
// App owns a captured interaction. Resolve only after first-admission checks;
// duplicate input IDs must keep querying the original request and result.
func authorizeInputAppScope(policy contracts.Workspace, platform, kind, operation, requested string, capturedApp string) (string, error) {
	app := requested
	primary := contracts.AppID(policy.Apps, platform, kind)
	if operation == "act" {
		// Act explicitly names the already-authorized App. It does not borrow
		// the primary App's authority for another foreground application.
		if capturedApp != "" && capturedApp != app {
			return "", errors.New("APP_CONTEXT_MISMATCH")
		}
	} else if inputUsesCapturedApp(operation) {
		app = capturedApp
	} else {
		if app == "" || app != primary {
			return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
		}
		if capturedApp != "" && capturedApp != app {
			return "", errors.New("APP_CONTEXT_MISMATCH")
		}
	}
	if app == "" || app != primary && !containsString(policy.AllowedApps[platform], app) &&
		!systemDialogInputAllowed(policy, platform, operation, app) {
		return "", errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	return app, nil
}
