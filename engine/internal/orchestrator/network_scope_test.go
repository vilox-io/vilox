package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func networkScopeTest(scope string) workersup.ManifestTest {
	test := workersup.ManifestTest{TestID: "scope-test", Title: "Scope test"}
	test.Options.Network.Scope = scope
	test.Options.Requires = map[string]json.RawMessage{}
	test.Options.TimeoutMs = 1000
	return test
}

func TestFrozenNetworkScopesChooseOnlyExactNamedRulesAndSubstituteVars(t *testing.T) {
	rule := map[string]any{"id": "profile", "action": "{{action}}", "method": "GET", "path": "/{{path}}", "status": 200, "body": `{"tier":"{{tier}}"}`}
	definition := workersup.Definition{Config: map[string]any{"mockScopes": map[string]any{
		"profile": []any{rule}, "other": []any{map[string]any{"id": "other", "action": "pass"}},
	}}}
	test := networkScopeTest("profile")
	test.Options.Network.Vars = map[string]any{"action": "mock", "path": "profile", "tier": 2}
	rules, err := networkRules(context.Background(), definition, test)
	if err != nil || len(rules) != 1 || rules[0].ID != "profile" || rules[0].Action != "mock" || rules[0].Path != "/profile" || rules[0].Body != `{"tier":"2"}` {
		t.Fatal("scope identity or existing variable substitution changed", rules, err)
	}
	if rule["action"] != "{{action}}" || rule["path"] != "/{{path}}" {
		t.Fatal("selection mutated the frozen template", rule)
	}
	test.Options.Network.Scope = "other"
	rules, err = networkRules(context.Background(), definition, test)
	if err != nil || len(rules) != 1 || rules[0].ID != "other" {
		t.Fatal("another scope inherited the previous rules", rules, err)
	}
	test.Options.Network.Scope = ""
	rules, err = networkRules(context.Background(), definition, test)
	if err != nil || len(rules) != 0 {
		t.Fatal("capture-only test applied Mock rules", rules, err)
	}
	test.Options.Network.Scope = "profile"
	test.Options.Network.Vars = nil
	if _, err = networkRules(context.Background(), definition, test); err == nil || err.Error() != "UNRESOLVED_MOCK_VARIABLE" {
		t.Fatal("unresolved variables stopped failing", err)
	}
}

func TestFrozenNetworkScopesRejectGlobalRulesAndInvalidMaps(t *testing.T) {
	for _, scope := range []string{"", "anything"} {
		for _, value := range []any{nil, []any{}, []any{map[string]any{"id": "unrelated", "action": "pass"}}} {
			for _, scopes := range []map[string]any{nil, {"anything": []any{map[string]any{"id": "known", "action": "pass"}}}} {
				config := map[string]any{"rules": value}
				if scopes != nil {
					config["mockScopes"] = scopes
				}
				if _, err := networkRules(context.Background(), workersup.Definition{Config: config}, networkScopeTest(scope)); err == nil || err.Error() != "UNSCOPED_MOCK_RULES_UNSUPPORTED" {
					t.Fatal("unscoped rules were ignored or selected", scope, config, err)
				}
			}
		}
	}
	for _, value := range []any{nil, "scope", []any{}, map[string]any{" ": []any{}}, map[string]any{"scope": nil}, map[string]any{"scope": []any{nil}}, map[string]any{"scope": []any{[]any{}}}} {
		for _, scope := range []string{"", "scope"} {
			if _, err := networkRules(context.Background(), workersup.Definition{Config: map[string]any{"mockScopes": value}}, networkScopeTest(scope)); err == nil || err.Error() != "INVALID_FROZEN_MOCK_SCOPES" {
				t.Fatal("malformed map survived selection", value, scope, err)
			}
		}
	}
	for _, scopes := range []map[string]any{nil, {}, {"known": []any{map[string]any{"id": "known", "action": "pass"}}}} {
		if _, err := networkRules(context.Background(), workersup.Definition{Config: map[string]any{"mockScopes": scopes}}, networkScopeTest("typo")); err == nil {
			t.Fatal("unknown scope acquired unrelated rules", scopes)
		}
	}
	if rules, err := networkRules(context.Background(), workersup.Definition{}, networkScopeTest("")); err != nil || len(rules) != 0 {
		t.Fatal("no-scope capture-only definition needs no Mock config", rules, err)
	}
}

func frozenScopeDefinition(t *testing.T, config map[string]any, scope string) workersup.Definition {
	t.Helper()
	snapshot := workersup.Snapshot{Version: "1.0.0", ProtocolVersion: contracts.ProtocolVersion, BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{networkScopeTest(scope)}, Config: config}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	valueHash, hashErr := workersup.SnapshotHash(raw)
	if hashErr != nil {
		t.Fatal(hashErr)
	}
	snapshot.Hash = valueHash
	raw, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	definition := workersup.Definition{WorkspaceID: "scope-workspace", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Manifest: snapshot.Manifest, Config: config}
	definition.DefinitionHash = workersup.DefinitionIdentity(definition.WorkspaceID, definition.SnapshotHash, nil)
	return definition
}

func TestFrozenNetworkScopeRejectionsPrecedeAcquisition(t *testing.T) {
	for _, scenario := range []struct {
		name, scope, code string
		config            map[string]any
	}{
		{"global-only", "typo", "UNSCOPED_MOCK_RULES_UNSUPPORTED", map[string]any{"rules": []any{map[string]any{"id": "unrelated", "action": "pass"}}}},
		{"global-null-no-scope", "", "UNSCOPED_MOCK_RULES_UNSUPPORTED", map[string]any{"rules": nil}},
		{"map-null", "scope", "INVALID_FROZEN_MOCK_SCOPES", map[string]any{"mockScopes": nil}},
		{"map-wrong-type", "scope", "INVALID_FROZEN_MOCK_SCOPES", map[string]any{"mockScopes": []any{}}},
		{"missing-scope", "typo", "FROZEN_MOCK_SCOPE_MISSING", map[string]any{"mockScopes": map[string]any{"known": []any{map[string]any{"id": "known", "action": "pass"}}}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			definition := frozenScopeDefinition(t, scenario.config, scenario.scope)
			if err = db.Put(context.Background(), "definition", definition.DefinitionHash, definition.WorkspaceID, definition); err != nil {
				t.Fatal(err)
			}
			// No downstream Worker/Authority/Net exists: validation must return
			// before even inspecting a runtime or acquiring a network/device owner.
			o := &Orchestrator{Store: db}
			_, err = o.Start(context.Background(), definition.WorkspaceID, definition.DefinitionHash, []string{"unreached-device"}, "draft", false, nil, false)
			if err == nil || err.Error() != scenario.code {
				t.Fatal("invalid frozen scope reached resource admission", err)
			}
			for _, kind := range []string{"run", "attempt", "hold", "network_session", "binding", "closure"} {
				rows, err := db.List(context.Background(), kind, definition.WorkspaceID)
				if err != nil || len(rows) != 0 {
					t.Fatal("rejected definition left runtime resources", kind, err, len(rows))
				}
			}
		})
	}
}
