package providers

import (
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestAllowedAppsIncludesSystemDialogPackages(t *testing.T) {
	record := contracts.PreparationRecord{Parameters: map[string]any{
		"allowedApps":      []string{"com.example.app"},
		"systemDialogApps": []string{"android", "com.android.permissioncontroller"},
	}}
	apps := AllowedApps(record)
	expected := []string{"com.example.app", "android", "com.android.permissioncontroller"}
	if len(apps) != len(expected) {
		t.Fatalf("AllowedApps() = %v, want %v", apps, expected)
	}
	for index := range expected {
		if apps[index] != expected[index] {
			t.Fatalf("AllowedApps() = %v, want %v", apps, expected)
		}
	}
}
