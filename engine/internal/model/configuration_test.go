package model

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"reflect"
	"testing"
)

func storedConfiguration(workspace, role string) Config {
	return Config{WorkspaceID: workspace, Role: role, Provider: "openai", Endpoint: "https://example.invalid/v1/chat/completions", Model: "configured-model", CredentialRef: "keychain:vilox/model-key",
		Budget: Budget{MaxSteps: 17, MaxTokens: 456789, MaxWallMs: 180001, MaxOutputTokens: 2047, MaxCostMicros: 76543, InputMicrosPerMillion: 123, OutputMicrosPerMillion: 456}}
}

func TestModelConfigurationReadPreservesAllFactsWithoutCredentialOrNetworkDependencies(t *testing.T) {
	g, workspace := setupModel(t)
	ctx := context.Background()
	want := storedConfiguration(workspace, "planner")
	// Go permits these int64 budgets. A reader must not truncate them to a
	// JavaScript number; clients unable to edit them precisely must refuse saving.
	want.Budget.MaxCostMicros = 9007199254740993
	if err := g.Store.Put(ctx, "model_config", workspace+":planner", workspace, want); err != nil {
		t.Fatal(err)
	}
	reader := &Gateway{Store: g.Store}
	before, err := g.Store.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reader.Configuration(ctx, workspace, "planner")
	if err != nil || !got.Configured || got.WorkspaceID != workspace || got.Role != "planner" || got.Config == nil || !reflect.DeepEqual(*got.Config, want) {
		t.Fatalf("configuration changed: %#v, %v", got, err)
	}
	if after, err := g.Store.Seq(ctx); err != nil || after != before {
		t.Fatalf("read mutated state: %v -> %v, %v", before, after, err)
	}
}

func TestModelConfigurationMissingIsExplicitAndRoleWorkspaceScoped(t *testing.T) {
	g, workspace := setupModel(t)
	ctx := context.Background()
	reader := &Gateway{Store: g.Store}
	missing, err := reader.Configuration(ctx, workspace, "reviewer")
	if err != nil || missing.Configured || missing.Config != nil || missing.WorkspaceID != workspace || missing.Role != "reviewer" {
		t.Fatal(missing, err)
	}
	for _, owner := range []string{workspace, "other"} {
		if owner != workspace {
			if err := g.Store.Put(ctx, "workspace", owner, owner, contracts.Workspace{WorkspaceID: owner}); err != nil {
				t.Fatal(err)
			}
		}
		config := storedConfiguration(owner, "planner")
		config.Model = owner + "-model"
		if err := g.Store.Put(ctx, "model_config", owner+":planner", owner, config); err != nil {
			t.Fatal(err)
		}
		got, err := reader.Configuration(ctx, owner, "planner")
		if err != nil || got.Config == nil || !reflect.DeepEqual(*got.Config, config) {
			t.Fatal(got, err)
		}
	}
	missing, err = reader.Configuration(ctx, "other", "diagnostic")
	if err != nil || missing.Configured || missing.Config != nil {
		t.Fatal(missing, err)
	}
}

func TestModelConfigurationRejectsInvalidOrCorruptIdentity(t *testing.T) {
	g, workspace := setupModel(t)
	ctx := context.Background()
	reader := &Gateway{Store: g.Store}
	for _, request := range [][2]string{{"", "planner"}, {workspace, "unknown"}, {workspace, ""}} {
		if _, err := reader.Configuration(ctx, request[0], request[1]); err == nil {
			t.Fatalf("invalid identity accepted: %q", request)
		}
	}
	if _, err := reader.Configuration(ctx, "absent", "planner"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("nonexistent workspace treated as unconfigured: %v", err)
	}
	for _, corrupt := range []Config{storedConfiguration("other", "planner"), storedConfiguration(workspace, "reviewer")} {
		if err := g.Store.Put(ctx, "model_config", workspace+":planner", workspace, corrupt); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.Configuration(ctx, workspace, "planner"); err == nil || err.Error() != "MODEL_CONFIG_IDENTITY_MISMATCH" {
			t.Fatalf("mismatched document accepted: %v", err)
		}
	}
	if err := g.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Configuration(ctx, workspace, "planner"); err == nil || err.Error() != "MODEL_CONFIG_WORKSPACE_MISMATCH" {
		t.Fatalf("mismatched workspace accepted: %v", err)
	}
}

func TestModelConfigurationDoesNotHideStorageOrDecodingFailure(t *testing.T) {
	g, workspace := setupModel(t)
	ctx := context.Background()
	reader := &Gateway{Store: g.Store}
	if err := g.Store.Put(ctx, "model_config", workspace+":planner", workspace, map[string]any{"workspaceId": workspace, "role": "planner", "budget": "invalid"}); err != nil {
		t.Fatal(err)
	}
	if result, err := reader.Configuration(ctx, workspace, "planner"); err == nil || result.Configured || result.Config != nil {
		t.Fatalf("decode failure became an editable missing configuration: %#v, %v", result, err)
	}
	if err := g.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if result, err := reader.Configuration(ctx, workspace, "planner"); err == nil || errors.Is(err, store.ErrNotFound) || result.Configured || result.Config != nil {
		t.Fatalf("store failure became missing configuration: %#v, %v", result, err)
	}
}
