package authority

import (
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestSystemDialogInputRequiresAcceptAndTap(t *testing.T) {
	base := contracts.Workspace{
		Apps:        map[string]string{"android": "com.example.app"},
		AllowedApps: map[string][]string{},
		Policy:      map[string]any{"systemDialogs": "accept"},
	}
	if app, err := authorizeInputAppScope(base, "android", "simulator", "act", "com.android.permissioncontroller", "com.android.permissioncontroller"); err != nil || app != "com.android.permissioncontroller" {
		t.Fatalf("accept permission tap = %q, %v", app, err)
	}
	if _, err := authorizeInputAppScope(base, "android", "simulator", "type", "", "com.android.permissioncontroller"); err == nil {
		t.Fatal("non-tap system input was authorized")
	}
	if !systemDialogActionAllowed(map[string]any{"action": map[string]any{"kind": "tap"}}) ||
		systemDialogActionAllowed(map[string]any{"action": map[string]any{"kind": "type"}}) {
		t.Fatal("system action kind guard is incorrect")
	}

	manual := base
	manual.Policy = map[string]any{"systemDialogs": "manual"}
	if _, err := authorizeInputAppScope(manual, "android", "simulator", "act", "com.android.permissioncontroller", "com.android.permissioncontroller"); err == nil {
		t.Fatal("manual system input was authorized")
	}

	defaultAccept := base
	defaultAccept.Policy = map[string]any{}
	if app, err := authorizeInputAppScope(defaultAccept, "android", "simulator", "tap", "", "android"); err != nil || app != "android" {
		t.Fatalf("default accept ANR tap = %q, %v", app, err)
	}
}
