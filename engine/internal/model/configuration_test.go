package model

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"reflect"
	"testing"
)

func storedConfiguration(workspace, id string) Config {
	return Config{WorkspaceID: workspace, ConnectionID: id, Provider: "openai", Protocol: "chat-completions", Endpoint: "https://example.invalid/v1/chat/completions", Model: "configured-model", APIKey: "fixture-api-key"}
}
func connectionParams(revision int64, connections []Config, bindings map[string]string) map[string]any {
	return map[string]any{"expectedRevision": revision, "connections": connections, "bindings": bindings}
}
func TestModelSettingsReadIsScopedAndDoesNotCallProviders(t *testing.T) {
	g, workspace := setupModel(t)
	ctx := context.Background()
	missing, err := g.Configuration(ctx, workspace)
	if err != nil || missing.Revision != 0 || len(missing.Connections) != 0 || len(missing.Bindings) != 0 {
		t.Fatal(missing, err)
	}
	want := storedConfiguration(workspace, "primary")
	data := settingsData{WorkspaceID: workspace, Connections: []Config{want}, Bindings: map[string]string{"generate": "primary", "vision": "primary"}}
	if err := g.Store.Put(ctx, "model_settings", workspace, workspace, data); err != nil {
		t.Fatal(err)
	}
	before, _ := g.Store.Seq(ctx)
	reader := &Gateway{Store: g.Store}
	got, err := reader.Configuration(ctx, workspace)
	if err != nil || got.Revision != 1 || !reflect.DeepEqual(got.settingsData, data) {
		t.Fatal(got, err)
	}
	if after, _ := g.Store.Seq(ctx); after != before {
		t.Fatal("configuration read mutated state")
	}
	config, _, err := reader.Start(ctx, workspace, VisionCapability)
	if err != nil || !reflect.DeepEqual(config, want) {
		t.Fatal(config, err)
	}
	if _, _, err = reader.Start(ctx, workspace, DecideCapability); err == nil {
		t.Fatal("unbound decision capability became configured")
	}
	if err := g.Store.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	other, err := reader.Configuration(ctx, "other")
	if err != nil || len(other.Connections) != 0 {
		t.Fatal("workspace connection leaked", other, err)
	}
}
func TestModelSettingsSaveIsAtomicAndRejectsStaleOrInvalidBindings(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	connection := storedConfiguration(w, "primary")
	first, err := g.Configure(ctx, w, connectionParams(0, []Config{connection}, map[string]string{"generate": "primary", "vision": "primary"}))
	if err != nil || first.Revision != 1 {
		t.Fatal(first, err)
	}
	changed := connection
	changed.Model = "next"
	if _, err = g.Configure(ctx, w, connectionParams(0, []Config{changed}, first.Bindings)); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale write", err)
	}
	for _, bindings := range []map[string]string{{"decide": "primary"}, {"generate": "missing"}, {"planner": "primary"}} {
		if _, err = g.Configure(ctx, w, connectionParams(1, []Config{changed}, bindings)); err == nil {
			t.Fatal("invalid binding saved", bindings)
		}
	}
	current, err := g.Configuration(ctx, w)
	if err != nil || !reflect.DeepEqual(current, first) {
		t.Fatal("rejected update partly changed settings", current, err)
	}
	second, err := g.Configure(ctx, w, connectionParams(1, []Config{changed}, map[string]string{"generate": "primary"}))
	if err != nil || second.Revision != 2 || len(second.Bindings) != 1 {
		t.Fatal(second, err)
	}
}
func TestModelSettingsDoNotReadOldRoleRecordsOrAcceptOldRequests(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	if err := g.Store.Put(ctx, "model_config", w+":planner", w, storedConfiguration(w, "ignored")); err != nil {
		t.Fatal(err)
	}
	current, err := g.Configuration(ctx, w)
	if err != nil || len(current.Connections) != 0 {
		t.Fatal("old role document was loaded", current, err)
	}
	if _, err = g.Configure(ctx, w, map[string]any{"role": "planner", "provider": "openai", "endpoint": "https://example.invalid", "model": "old"}); err == nil {
		t.Fatal("old request accepted")
	}
	for _, old := range []string{"planner", "reviewer", "diagnostic"} {
		if _, _, err := g.Start(ctx, w, old); err == nil {
			t.Fatal("old role alias accepted", old)
		}
	}
}
func TestModelSettingsRejectCorruptOwnershipAndDecodeFailures(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	for _, data := range []any{
		settingsData{WorkspaceID: "other", Connections: []Config{}, Bindings: map[string]string{}},
		settingsData{WorkspaceID: w, Connections: []Config{storedConfiguration("other", "primary")}, Bindings: map[string]string{}},
		map[string]any{"workspaceId": w, "connections": "broken", "bindings": map[string]string{}},
	} {
		if err := g.Store.Put(ctx, "model_settings", w, w, data); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Configuration(ctx, w); err == nil {
			t.Fatal("corrupt settings hidden")
		}
	}
	if _, err := g.Configuration(ctx, ""); err == nil {
		t.Fatal("empty workspace accepted")
	}
	if _, err := g.Configuration(ctx, "absent"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}
