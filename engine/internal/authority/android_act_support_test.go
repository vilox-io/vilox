package authority

import (
	"encoding/json"
	"os"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

// The Android production /v2/hello adapter is checked against this same file
// by NativeActAndroidTest. This is capability admission, not device acceptance.
func TestAndroidProductionActCapabilityAdmitsPortableIdentity(t *testing.T) {
	raw, err := os.ReadFile("../../../contracts/testdata/android-act-support.json")
	if err != nil {
		t.Fatal(err)
	}
	var support contracts.NativeActSupport
	if err = json.Unmarshal(raw, &support); err != nil {
		t.Fatal(err)
	}
	if err = contracts.Validate("NativeActSupport", support); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{Platform: "android", Capabilities: map[string]contracts.Capability{"act": {Status: "available", ActSupport: &support}}}
	for name, selector := range map[string]any{
		"ordinary locator": map[string]any{"id": "login"},
		"identity fields":  map[string]any{"id": "login", "enabled": true},
		"combined locator": map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "login"}, map[string]any{"visible": true}}},
	} {
		t.Run(name, func(t *testing.T) {
			params := map[string]any{"target": map[string]any{"selector": selector}, "action": map[string]any{"kind": "tap"}}
			if err := validateActSupport(device, params); err != nil {
				t.Fatal("Android advertises and implements this selector; host rejected it", err)
			}
		})
	}
	params := map[string]any{"target": map[string]any{"selector": map[string]any{"text": map[string]any{"mode": "regex", "pattern": "login"}}}, "action": map[string]any{"kind": "tap"}}
	if err := validateActSupport(device, params); err == nil || err.Error() != "NATIVE_ACT_TEXT_MATCH_UNSUPPORTED" {
		t.Fatal("capability admission widened Android's actual text subset", err)
	}
}
