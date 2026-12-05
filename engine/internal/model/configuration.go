package model

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

const (
	GenerateCapability = "generate"
	VisionCapability   = "vision"
)

type settingsData struct {
	WorkspaceID string            `json:"workspaceId"`
	Connections []Config          `json:"connections"`
	Bindings    map[string]string `json:"bindings"`
}
type Settings struct {
	settingsData
	Revision int64 `json:"revision"`
}

type connectionView struct {
	WorkspaceID        string            `json:"workspaceId"`
	ConnectionID       string            `json:"connectionId"`
	Provider           string            `json:"provider"`
	Protocol           string            `json:"protocol"`
	ExperimentalImages bool              `json:"experimentalImages,omitempty"`
	ReasoningEffort    string            `json:"reasoningEffort,omitempty"`
	OutputTokenLimit   int64             `json:"outputTokenLimit,omitempty"`
	Endpoint           string            `json:"endpoint"`
	Model              string            `json:"model"`
	APIKeyEnv          string            `json:"apiKeyEnv,omitempty"`
	APIKeySet          bool              `json:"apiKeySet"`
	Headers            map[string]string `json:"headers,omitempty"`
}

func (s Settings) MarshalJSON() ([]byte, error) {
	connections := make([]connectionView, len(s.Connections))
	for index, connection := range s.Connections {
		connections[index] = connectionView{
			WorkspaceID:        connection.WorkspaceID,
			ConnectionID:       connection.ConnectionID,
			Provider:           connection.Provider,
			Protocol:           connection.Protocol,
			ExperimentalImages: connection.ExperimentalImages,
			ReasoningEffort:    connection.ReasoningEffort,
			OutputTokenLimit:   connection.OutputTokenLimit,
			Endpoint:           connection.Endpoint,
			Model:              connection.Model,
			APIKeyEnv:          connection.APIKeyEnv,
			APIKeySet:          connection.APIKey != "" || os.Getenv(connection.APIKeyEnv) != "",
			Headers:            connection.Headers,
		}
	}
	return json.Marshal(struct {
		WorkspaceID string            `json:"workspaceId"`
		Connections []connectionView  `json:"connections"`
		Bindings    map[string]string `json:"bindings"`
		Revision    int64             `json:"revision"`
	}{
		WorkspaceID: s.WorkspaceID,
		Connections: connections,
		Bindings:    s.Bindings,
		Revision:    s.Revision,
	})
}

type SettingsUpdate struct {
	ExpectedRevision int64             `json:"expectedRevision"`
	Connections      []Config          `json:"connections"`
	Bindings         map[string]string `json:"bindings"`
}

// Configuration reads one atomic connection/binding snapshot. Source code,
// credentials from other workspaces, and prior model_config records are not
// configuration sources for this contract.
func (g *Gateway) Configuration(ctx context.Context, workspace string) (Settings, error) {
	result := Settings{settingsData: settingsData{WorkspaceID: workspace, Connections: []Config{}, Bindings: map[string]string{}}}
	if workspace == "" {
		return result, errors.New("WORKSPACE_REQUIRED")
	}
	var project contracts.Workspace
	if _, err := g.Store.GetInWorkspace(ctx, "workspace", workspace, workspace, &project); err != nil {
		return result, err
	}
	if project.WorkspaceID != workspace {
		return result, errors.New("MODEL_CONFIG_WORKSPACE_MISMATCH")
	}
	var data settingsData
	revision, err := g.Store.GetInWorkspace(ctx, "model_settings", workspace, workspace, &data)
	if errors.Is(err, store.ErrNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if data.WorkspaceID != workspace || data.Connections == nil || data.Bindings == nil {
		return result, errors.New("MODEL_CONFIG_IDENTITY_MISMATCH")
	}
	for _, connection := range data.Connections {
		if connection.WorkspaceID != workspace {
			return result, errors.New("MODEL_CONFIG_IDENTITY_MISMATCH")
		}
	}
	return Settings{settingsData: data, Revision: revision}, nil
}

func supports(protocol, capability string) bool {
	switch protocol {
	case "openai-responses", "chat-completions", "anthropic-messages":
		return capability == GenerateCapability || capability == VisionCapability
	default:
		return false
	}
}

// Configure replaces a reviewed settings revision atomically, including its
// capability assignments. There is no partial save-then-bind state.
func (g *Gateway) Configure(ctx context.Context, workspace string, params map[string]any) (Settings, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return Settings{}, err
	}
	var update SettingsUpdate
	if err = json.Unmarshal(raw, &update); err != nil {
		return Settings{}, err
	}
	current, err := g.Configuration(ctx, workspace)
	if err != nil {
		return Settings{}, err
	}
	if current.Revision != update.ExpectedRevision {
		return Settings{}, store.ErrConflict
	}
	connections := make(map[string]Config)
	for index := range update.Connections {
		connection := &update.Connections[index]
		if connection.WorkspaceID != "" && connection.WorkspaceID != workspace {
			return Settings{}, errors.New("MODEL_CONFIG_WORKSPACE_MISMATCH")
		}
		connection.WorkspaceID = workspace
		if _, duplicate := connections[connection.ConnectionID]; duplicate {
			return Settings{}, errors.New("MODEL_CONNECTION_DUPLICATE")
		}
		if !supports(connection.Protocol, GenerateCapability) {
			return Settings{}, errors.New("MODEL_PROTOCOL_UNSUPPORTED")
		}
		if connection.OutputTokenLimit != 0 && connection.Protocol != "anthropic-messages" {
			return Settings{}, errors.New("MODEL_OUTPUT_TOKEN_LIMIT_UNSUPPORTED")
		}
		if err := validateHeaders(connection.Headers); err != nil {
			return Settings{}, err
		}
		u, local, err := validateEndpoint(*connection, false)
		if err != nil {
			return Settings{}, err
		}
		if local {
			resolver := g.resolver
			if resolver == nil {
				resolver = net.DefaultResolver
			}
			if _, err := resolveLoopback(ctx, resolver, u.Hostname()); err != nil {
				return Settings{}, err
			}
		}
		connections[connection.ConnectionID] = *connection
	}
	for capability, id := range update.Bindings {
		connection, found := connections[id]
		if !found || !supports(connection.Protocol, capability) {
			return Settings{}, errors.New("MODEL_CAPABILITY_BINDING_INVALID")
		}
	}
	data := settingsData{WorkspaceID: workspace, Connections: update.Connections, Bindings: update.Bindings}
	doc := store.Doc{Kind: "model_settings", ID: workspace, Workspace: workspace, Value: data, Expected: &update.ExpectedRevision}
	if update.ExpectedRevision == 0 {
		doc.Expected = nil
		doc.CreateOnly = true
	}
	if err := g.Store.Batch(ctx, []store.Doc{doc}, "model.settings_changed", workspace, map[string]any{"bindings": update.Bindings}); err != nil {
		return Settings{}, err
	}
	g.retireClients(workspace)
	return Settings{settingsData: data, Revision: update.ExpectedRevision + 1}, nil
}

// Set updates the generation connection. With no connection configured it
// creates one from provider, baseUrl, model and an optional apiKey or apiKeyEnv.
func (g *Gateway) Set(ctx context.Context, workspace string, params map[string]any) (Settings, error) {
	current, err := g.Configuration(ctx, workspace)
	if err != nil {
		return Settings{}, err
	}
	if len(current.Connections) == 0 {
		provider := strings.ToLower(strings.TrimSpace(stringParam(params, "provider")))
		baseURL := strings.TrimSpace(stringParam(params, "baseUrl"))
		modelName := strings.TrimSpace(stringParam(params, "model"))
		if provider == "" || baseURL == "" || modelName == "" {
			return Settings{}, errors.New("MODEL_CONNECTION_PARAMETERS_REQUIRED")
		}
		protocol, ok := providerProtocol(provider)
		if !ok || !supports(protocol, GenerateCapability) {
			return Settings{}, errors.New("MODEL_PROTOCOL_UNSUPPORTED")
		}
		connection := Config{
			WorkspaceID:     workspace,
			ConnectionID:    "default",
			Provider:        provider,
			Protocol:        protocol,
			Endpoint:        baseURL,
			Model:           modelName,
			ReasoningEffort: stringParam(params, "reasoning"),
			APIKeyEnv:       strings.TrimSpace(stringParam(params, "apiKeyEnv")),
			APIKey:          strings.TrimSpace(stringParam(params, "apiKey")),
		}
		return g.Configure(ctx, workspace, map[string]any{
			"expectedRevision": current.Revision,
			"connections":      []Config{connection},
			"bindings":         capabilityBindings(connection),
		})
	}
	index := 0
	if id := current.Bindings[GenerateCapability]; id != "" {
		for i, connection := range current.Connections {
			if connection.ConnectionID == id {
				index = i
				break
			}
		}
	}
	if value, ok := params["provider"].(string); ok && value != "" {
		provider := strings.ToLower(strings.TrimSpace(value))
		protocol, ok := providerProtocol(provider)
		if !ok || !supports(protocol, GenerateCapability) {
			return Settings{}, errors.New("MODEL_PROTOCOL_UNSUPPORTED")
		}
		current.Connections[index].Provider = provider
		current.Connections[index].Protocol = protocol
	}
	if value, ok := params["model"].(string); ok && value != "" {
		current.Connections[index].Model = value
	}
	if value, ok := params["baseUrl"].(string); ok && strings.TrimSpace(value) != "" {
		current.Connections[index].Endpoint = strings.TrimSpace(value)
	}
	if value, ok := params["reasoning"].(string); ok {
		current.Connections[index].ReasoningEffort = value
	}
	// The Engine runs under launchd and never sees shell exports, so a key can
	// be stored directly. Setting one form clears the other.
	if value, ok := params["apiKey"].(string); ok && strings.TrimSpace(value) != "" {
		current.Connections[index].APIKey = strings.TrimSpace(value)
		current.Connections[index].APIKeyEnv = ""
	}
	if value, ok := params["apiKeyEnv"].(string); ok && strings.TrimSpace(value) != "" {
		current.Connections[index].APIKeyEnv = strings.TrimSpace(value)
		current.Connections[index].APIKey = ""
	}
	bindings := current.Bindings
	if bindings == nil {
		bindings = map[string]string{}
	}
	for capability, id := range capabilityBindings(current.Connections[index]) {
		bindings[capability] = id
	}
	return g.Configure(ctx, workspace, map[string]any{
		"expectedRevision": current.Revision,
		"connections":      current.Connections,
		"bindings":         bindings,
	})
}

// capabilityBindings assigns every capability the connection's protocol
// supports to that connection. Generate is always bound because Set requires
// a generation-capable protocol; vision follows the same matrix so a
// configured model can also answer visual checks.
func capabilityBindings(connection Config) map[string]string {
	bindings := map[string]string{GenerateCapability: connection.ConnectionID}
	for _, capability := range []string{VisionCapability} {
		if supports(connection.Protocol, capability) {
			bindings[capability] = connection.ConnectionID
		}
	}
	return bindings
}

func providerProtocol(provider string) (string, bool) {
	switch provider {
	case "openai":
		return "openai-responses", true
	case "anthropic":
		return "anthropic-messages", true
	case "local":
		return "chat-completions", true
	default:
		return "", false
	}
}

func stringParam(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func (g *Gateway) Start(ctx context.Context, workspace, capability string) (Config, *Session, error) {
	if capability != GenerateCapability && capability != VisionCapability {
		return Config{}, nil, errors.New("MODEL_CAPABILITY_INVALID")
	}
	settings, err := g.Configuration(ctx, workspace)
	if err != nil {
		return Config{}, nil, err
	}
	id := settings.Bindings[capability]
	for _, connection := range settings.Connections {
		if id != "" && connection.ConnectionID == id {
			if !supports(connection.Protocol, capability) {
				return Config{}, nil, errors.New("MODEL_CAPABILITY_BINDING_INVALID")
			}
			return connection, &Session{Started: time.Now()}, nil
		}
	}
	return Config{}, nil, errors.New("MODEL_CAPABILITY_NOT_CONFIGURED")
}
