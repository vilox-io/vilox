package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/json"
	"reflect"
	"testing"
)

func modelConfigurationAPI(t *testing.T) (*Server, string, model.Config) {
	t.Helper()
	s, _ := testAPI(t)
	ctx := context.Background()
	for _, workspace := range []string{"one", "two"} {
		if err := s.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace, Policy: map[string]any{"mcp": map[string]any{"view": true}}}); err != nil {
			t.Fatal(err)
		}
	}
	config := model.Config{WorkspaceID: "one", Role: "planner", Provider: "anthropic", Endpoint: "https://example.invalid/v1/messages", Model: "saved-model", CredentialRef: "keychain:vilox/model-key",
		Budget: model.Budget{MaxSteps: 17, MaxTokens: 456789, MaxWallMs: 180001, MaxOutputTokens: 2047, MaxCostMicros: 76543, InputMicrosPerMillion: 123, OutputMicrosPerMillion: 456}}
	if err := s.Store.Put(ctx, "model_config", "one:planner", "one", config); err != nil {
		t.Fatal(err)
	}
	// No Privacy or Evidence service: a view operation must never resolve the
	// credential reference, bootstrap privacy keys, or call the model endpoint.
	s.Model = &model.Gateway{Store: s.Store}
	token, err := s.Auth.Client(ctx, "model-viewer", "desktop", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	return s, token, config
}

func configurationResult(t *testing.T, response contracts.APIResponse) model.Configuration {
	t.Helper()
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	if err := contracts.Validate("ModelConfigurationResult", response.Result); err != nil {
		t.Fatalf("noncanonical model configuration response: %v", err)
	}
	encoded, err := json.Marshal(response.Result)
	if err != nil {
		t.Fatal(err)
	}
	var result model.Configuration
	if err := contracts.DecodeJSON(encoded, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestModelConfigurationRPCIsReadOnlyAndPreservesAllSafeFacts(t *testing.T) {
	s, token, config := modelConfigurationAPI(t)
	ctx := context.Background()
	before, err := s.Store.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info, ok := contracts.Methods["model.get"]
	if !ok || info.Scope != "view" || info.Mutates || info.Human {
		t.Fatalf("model.get must be a canonical read-only view method: %#v", info)
	}
	status, response := request(t, s, token, "model.get", "one", "", map[string]any{"role": "planner"})
	if status != 200 {
		t.Fatal(status, response.Error)
	}
	got := configurationResult(t, response)
	if !got.Configured || got.Config == nil || !reflect.DeepEqual(*got.Config, config) {
		t.Fatalf("saved model configuration was changed: %#v", got)
	}
	if after, err := s.Store.Seq(ctx); err != nil || after != before {
		t.Fatalf("model read mutated state: %s -> %s, %v", before, after, err)
	}
	for _, owner := range []struct{ workspace, role string }{{"one", "reviewer"}, {"two", "planner"}} {
		status, response = request(t, s, token, "model.get", owner.workspace, "", map[string]any{"role": owner.role})
		missing := configurationResult(t, response)
		if status != 200 || missing.Configured || missing.Config != nil || missing.WorkspaceID != owner.workspace || missing.Role != owner.role {
			t.Fatal(status, missing)
		}
	}
}

func TestModelConfigurationRPCEnforcesWorkspaceRoleAndViewPermissions(t *testing.T) {
	s, viewer, _ := modelConfigurationAPI(t)
	ctx := context.Background()
	bootstrap, err := s.Auth.Client(ctx, "model-mcp-root", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := s.Auth.Authenticate(ctx, "Bearer "+bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	delegated, err := s.Auth.DelegateMCP(ctx, principal, "one")
	if err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, delegated["token"].(string), "model.get", "one", "", map[string]any{"role": "planner"})
	if status != 200 || response.Error.Code != "" || !configurationResult(t, response).Configured {
		t.Fatal(status, response.Error)
	}
	status, response = request(t, s, delegated["token"].(string), "model.get", "two", "", map[string]any{"role": "planner"})
	if status != 403 || response.Result != nil {
		t.Fatalf("project token escaped its workspace: %d, %#v", status, response)
	}
	for _, test := range []struct {
		workspace string
		params    map[string]any
		status    int
	}{{"", map[string]any{"role": "planner"}, 400}, {"one", map[string]any{"role": "legacy"}, 400}, {"one", map[string]any{}, 400}, {"one", map[string]any{"role": "planner", "includeSecret": true}, 400}, {"absent", map[string]any{"role": "planner"}, 404}} {
		status, response = request(t, s, viewer, "model.get", test.workspace, "", test.params)
		if status != test.status || response.Error.Code == "" || response.Result != nil {
			t.Fatalf("invalid request accepted: %#v -> %d, %#v", test, status, response)
		}
	}
	noView, err := s.Auth.Client(ctx, "model-non-viewer", "desktop", []string{"run"})
	if err != nil {
		t.Fatal(err)
	}
	status, response = request(t, s, noView, "model.get", "one", "", map[string]any{"role": "planner"})
	if status != 403 || response.Result != nil {
		t.Fatal(status, response)
	}
}

func TestModelConfigurationRPCCorruptDataIsAnErrorNotUnconfigured(t *testing.T) {
	s, token, config := modelConfigurationAPI(t)
	config.WorkspaceID = "two"
	if err := s.Store.Put(context.Background(), "model_config", "one:planner", "one", config); err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, token, "model.get", "one", "", map[string]any{"role": "planner"})
	if status != 200 || response.Error.Code != "MODEL_CONFIG_IDENTITY_MISMATCH" || response.Result != nil {
		t.Fatalf("corruption became missing configuration: %d, %#v", status, response)
	}
}
