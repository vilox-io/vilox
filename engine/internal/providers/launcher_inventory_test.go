package providers

import (
	"dev.vilox/engine/internal/contracts"
	"reflect"
	"strings"
	"testing"
)

func TestPriorLauncherClosureRequiresCompleteInventoryAndAbsence(t *testing.T) {
	r := contracts.PreparationRecord{PreparationID: "prepare_owned", BindingProof: map[string]any{"debugTarget": "OWNED123"}}
	for _, tc := range []struct {
		name, platform, inventory string
		wantError                 string
	}{
		{"Darwin nobody UID is a valid unrelated owner", "ios", "   -2   411 /usr/sbin/distnoted agent\n503 11 /bin/launchd\n", ""},
		{"no original producer", "android", "503 10 /bin/launchd\n503 11 adb -s OTHER shell am instrument dev.vilox.mobile/.ViloxInstrumentation\n", ""},
		{"original producer", "android", "503 11 adb -s OWNED123 shell am instrument dev.vilox.mobile/.ViloxInstrumentation\n", "PRIOR_LAUNCHER_STILL_PRESENT"},
		{"unrelated command", "android", "503 11 adb -s OWNED123 shell getprop\n", ""},
		{"iOS original producer", "ios", "503 11 xcodebuild test-without-building -xctestrun /private/prepare_owned/run.xctestrun\n", "PRIOR_LAUNCHER_STILL_PRESENT"},
		{"iOS other preparation", "ios", "503 11 xcodebuild test-without-building -xctestrun /private/prepare_other/run.xctestrun\n", ""},
		{"Harmony original producer", "harmony", "503 11 hdc -t OWNED123 shell aa test -s vilox_action serve -s vilox_preparation prepare_owned\n", "PRIOR_LAUNCHER_STILL_PRESENT"},
		{"empty inventory", "android", "", "PRIOR_LAUNCHER_INVENTORY_INCOMPLETE"},
		{"truncated inventory", "android", "503 11 adb", "PRIOR_LAUNCHER_INVENTORY_INCOMPLETE"},
		{"invalid inventory", "android", "UID PID COMMAND\n", "PRIOR_LAUNCHER_INVENTORY_INVALID"},
		{"unsupported platform", "unknown", "503 11 idle\n", "PRIOR_LAUNCHER_PLATFORM_UNSUPPORTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := absentPriorLauncher([]byte(tc.inventory), 503, tc.platform, r)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != tc.wantError {
				t.Fatalf("expected %s, got %v", tc.wantError, err)
			}
		})
	}
	if err := absentPriorLauncher([]byte(strings.Repeat(" ", 4<<20)+"\n"), 503, "android", r); err == nil {
		t.Fatal("bounded command output was accepted as a complete inventory")
	}
}

func TestRuntimeCapabilitiesPreserveSupportedKeysWithoutGrantingMissingOperations(t *testing.T) {
	native := map[string]contracts.Capability{"key": {Operation: "key", Status: "available", Basis: "native primitive available", CertaintyMode: "native_rpc", ProtocolVersion: contracts.NativeProtocolVersion, SupportedKeys: []string{"Enter", "Backspace"}}}
	capabilities := RuntimeCapabilities("ios", native)
	if capabilities["key"].Status != "available" || len(capabilities["key"].SupportedKeys) != 2 {
		t.Fatal("native key capability was lost", capabilities["key"])
	}
	for _, op := range []string{"tap", "longPress", "doubleTap", "act", "drag", "pinch", "background"} {
		if capabilities[op].Status != "unsupported" {
			t.Fatal("unreported operation was granted", op)
		}
	}
	native["key"] = contracts.Capability{Operation: "key", Status: "available", CertaintyMode: "tool", ProtocolVersion: contracts.NativeProtocolVersion}
	if RuntimeCapabilities("ios", native)["key"].Status != "unsupported" {
		t.Fatal("untrusted native certainty mode was granted")
	}
}

func TestRuntimeCapabilitiesPreserveDeclaredAtomicOperations(t *testing.T) {
	for _, platform := range []string{"android", "ios", "harmony"} {
		t.Run(platform, func(t *testing.T) {
			native := map[string]contracts.Capability{}
			for _, op := range []string{"longPress", "doubleTap", "act"} {
				native[op] = contracts.Capability{Operation: op, Status: "available", Basis: "native implementation", CertaintyMode: "native_rpc", ProtocolVersion: contracts.NativeProtocolVersion}
			}
			actual := RuntimeCapabilities(platform, native)
			for op, capability := range native {
				capability.ProbedAt = actual[op].ProbedAt
				if capability.ProbedAt == "" || !reflect.DeepEqual(actual[op], capability) {
					t.Fatalf("%s capability lost: %#v", op, actual[op])
				}
			}
		})
	}
}
