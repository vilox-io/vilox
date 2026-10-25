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
	config := model.Config{WorkspaceID: "one", ConnectionID: "primary", Protocol: "anthropic-messages", Provider: "anthropic", Endpoint: "https://example.invalid/v1/messages", Model: "saved-model", APIKey: "external-model-api-key"}
	s.Model = &model.Gateway{Store: s.Store}
	if _, err := s.Model.Configure(ctx, "one", map[string]any{"expectedRevision": 0, "connections": []model.Config{config}, "bindings": map[string]string{"generate": "primary", "vision": "primary"}}); err != nil {
		t.Fatal(err)
	}
	// Reading stored configuration does not call the model endpoint.
	s.Model = &model.Gateway{Store: s.Store}
	token, err := s.Auth.Client(ctx, "model-viewer", "desktop", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	return s, token, config
}

func configurationResult(t *testing.T, response contracts.APIResponse) model.Settings {
	t.Helper()
	if response.Error.Code != "" {
		t.Fatal(response.Error)
	}
	if err := contracts.Validate("ModelSettings", response.Result); err != nil {
		t.Fatalf("noncanonical model configuration response: %v", err)
	}
	encoded, err := json.Marshal(response.Result)
	if err != nil {
		t.Fatal(err)
	}
	var result model.Settings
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
	status, response := request(t, s, token, "model.get", "one", "", map[string]any{})
	if status != 200 {
		t.Fatal(status, response.Error)
	}
	got := configurationResult(t, response)
	if got.Revision != 1 || len(got.Connections) != 1 || !reflect.DeepEqual(got.Connections[0], config) || got.Bindings["vision"] != "primary" {
		t.Fatalf("saved model configuration was changed: %#v", got)
	}
	if after, err := s.Store.Seq(ctx); err != nil || after != before {
		t.Fatalf("model read mutated state: %s -> %s, %v", before, after, err)
	}
	status, response = request(t, s, token, "model.get", "two", "", map[string]any{})
	missing := configurationResult(t, response)
	if status != 200 || missing.Revision != 0 || len(missing.Connections) != 0 || len(missing.Bindings) != 0 || missing.WorkspaceID != "two" {
		t.Fatal(status, missing)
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
	status, response := request(t, s, delegated["token"].(string), "model.get", "one", "", map[string]any{})
	if status != 200 || response.Error.Code != "" || len(configurationResult(t, response).Connections) != 1 {
		t.Fatal(status, response.Error)
	}
	status, response = request(t, s, delegated["token"].(string), "model.get", "two", "", map[string]any{})
	if status != 403 || response.Result != nil {
		t.Fatalf("project token escaped its workspace: %d, %#v", status, response)
	}
	for _, test := range []struct {
		workspace string
		params    map[string]any
		status    int
	}{{"", map[string]any{}, 400}, {"one", map[string]any{"role": "legacy"}, 400}, {"one", map[string]any{"role": "planner"}, 400}, {"one", map[string]any{"role": "planner", "includeSecret": true}, 400}, {"absent", map[string]any{}, 404}} {
		status, response = request(t, s, viewer, "model.get", test.workspace, "", test.params)
		if status != test.status || response.Error.Code == "" || response.Result != nil {
			t.Fatalf("invalid request accepted: %#v -> %d, %#v", test, status, response)
		}
	}
	noView, err := s.Auth.Client(ctx, "model-non-viewer", "desktop", []string{"run"})
	if err != nil {
		t.Fatal(err)
	}
	status, response = request(t, s, noView, "model.get", "one", "", map[string]any{})
	if status != 403 || response.Result != nil {
		t.Fatal(status, response)
	}
}

func TestModelConfigurationRPCCorruptDataIsAnErrorNotUnconfigured(t *testing.T) {
	s, token, config := modelConfigurationAPI(t)
	config.WorkspaceID = "two"
	if err := s.Store.Put(context.Background(), "model_settings", "one", "one", map[string]any{"workspaceId": "one", "connections": []model.Config{config}, "bindings": map[string]string{"generate": "primary"}}); err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, token, "model.get", "one", "", map[string]any{})
	if status != 200 || response.Error.Code != "MODEL_CONFIG_IDENTITY_MISMATCH" || response.Result != nil {
		t.Fatalf("corruption became missing configuration: %d, %#v", status, response)
	}
}
