package orchestrator

import (
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func TestFrozenNetworkEnvironmentRetainsPresenceAndCompleteWorkspaceSnapshot(t *testing.T) {
	want := contracts.NetworkEnvironment{HostsOverrides: map[string]string{"api.fixture": "127.0.0.1"}, RequestHeaderOverrides: map[string][]string{"X-Color": {"frozen"}}}
	definition := workersup.Definition{Config: map[string]any{"workspaceSnapshot": map[string]any{
		"apps": map[string]string{"ios": "dev.vilox.fixture"}, "allowedApps": map[string][]string{"ios": {"dev.vilox.fixture"}}, "backendOrigins": []string{"http://127.0.0.1:12345"}, "networkEnvironment": want,
	}}}
	var test workersup.ManifestTest
	got, err := frozenNetworkEnvironment(definition, test)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("normal snapshot projection rejected apps or origins", got, err)
	}
	test.Options.Network.Environment = &contracts.NetworkEnvironment{}
	got, err = frozenNetworkEnvironment(definition, test)
	if err != nil || len(got.HostsOverrides) != 0 || len(got.RequestHeaderOverrides) != 0 {
		t.Fatal("explicit {} inherited workspace defaults", got, err)
	}
	local := contracts.NetworkEnvironment{RequestHeaderOverrides: map[string][]string{"X-Only": {"local"}}}
	test.Options.Network.Environment = &local
	got, err = frozenNetworkEnvironment(definition, test)
	if err != nil || !reflect.DeepEqual(got, local) {
		t.Fatal("test environment merged unwanted workspace routing", got, err)
	}
	if !reflect.DeepEqual(definition.Config["workspaceSnapshot"].(map[string]any)["networkEnvironment"], want) {
		t.Fatal("selection mutated frozen defaults")
	}
}

func TestFrozenNetworkEnvironmentRejectsNullAndUnknownKeysBeforeProjection(t *testing.T) {
	for _, value := range []any{nil, map[string]any{"requestHeaders": map[string]string{"X-Hidden": "not-an-override"}}, map[string]any{"hostsOverrides": map[string]string{"api.fixture": "not-an-IP"}}} {
		definition := workersup.Definition{Config: map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]string{"android": "dev.vilox.fixture"}, "networkEnvironment": value}}}
		if _, err := frozenNetworkEnvironment(definition, workersup.ManifestTest{}); err == nil {
			t.Fatal("invalid frozen environment became an empty success", value)
		}
	}
}
