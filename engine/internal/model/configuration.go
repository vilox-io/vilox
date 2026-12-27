package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	GenerateCapability = "generate"
	DecideCapability   = "decide"
	VisionCapability   = "vision"
)

type settingsData struct {
	WorkspaceID string            `json:"workspaceId"`
	Connections []Config          `json:"connections"`
	Bindings    map[string]string `json:"bindings"`
}
type Settings struct {
	envKeys map[string]bool
	settingsData
	Revision int64 `json:"revision"`
}

type connectionView struct {
	WorkspaceID      string `json:"workspaceId"`
	ConnectionID     string `json:"connectionId"`
	Provider         string `json:"provider"`
	Protocol         string `json:"protocol"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	OutputTokenLimit int64  `json:"outputTokenLimit,omitempty"`
	Endpoint         string `json:"endpoint"`
	Model            string `json:"model"`
	APIKeyEnv        string `json:"apiKeyEnv,omitempty"`
	APIKeySet        bool   `json:"apiKeySet"`
}

func (s Settings) MarshalJSON() ([]byte, error) {
	connections := make([]connectionView, len(s.Connections))
	for index, connection := range s.Connections {
		connections[index] = connectionView{
			WorkspaceID:      connection.WorkspaceID,
			ConnectionID:     connection.ConnectionID,
			Provider:         connection.Provider,
			Protocol:         connection.Protocol,
			ReasoningEffort:  connection.ReasoningEffort,
			OutputTokenLimit: connection.OutputTokenLimit,
			Endpoint:         connection.Endpoint,
			Model:            connection.Model,
			APIKeyEnv:        connection.APIKeyEnv,
			APIKeySet:        connection.APIKey != "" || s.envKeys[connection.APIKeyEnv],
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
	var data settingsData
	revision, err := g.Store.GetInWorkspace(ctx, "model_settings", workspace, workspace, &data)
	if errors.Is(err, store.ErrNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if data.Connections == nil {
		data.Connections = []Config{}
	}
	if data.Bindings == nil {
		data.Bindings = map[string]string{}
	}
	result = Settings{settingsData: data, Revision: revision}
	for _, connection := range data.Connections {
		if connection.APIKeyEnv == "" {
			continue
		}
		status, err := (&envvars.Service{Store: g.Store}).Status(ctx, workspace)
		if err != nil {
			return Settings{}, err
		}
		result.envKeys = make(map[string]bool, len(status.Values))
		for key, item := range status.Values {
			result.envKeys[key] = item.Set && item.Length > 0
		}
		break
	}
	return result, nil
}

func supports(protocol, capability string) bool {
	switch protocol {
	case "openai-responses", "chat-completions", "anthropic-messages":
		return capability == GenerateCapability || capability == DecideCapability || capability == VisionCapability
	default:
		return false
	}
}

// Configure replaces the settings document atomically, including its capability
// assignments. The stored revision is the compare-and-swap value; there is no
// partial save-then-bind state.
func (g *Gateway) Configure(ctx context.Context, workspace string, expected int64, values []Config, bindings map[string]string) (Settings, error) {
	connections := make(map[string]Config)
	for index := range values {
		connection := &values[index]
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
		u, local, err := validateEndpoint(*connection)
		if err != nil {
			return Settings{}, err
		}
		if local {
			if _, err := resolveLoopback(ctx, net.DefaultResolver, u.Hostname()); err != nil {
				return Settings{}, err
			}
		}
		connections[connection.ConnectionID] = *connection
	}
	for capability, id := range bindings {
		connection, found := connections[id]
		if !found || !supports(connection.Protocol, capability) {
			return Settings{}, errors.New("MODEL_CAPABILITY_BINDING_INVALID")
		}
	}
	data := settingsData{WorkspaceID: workspace, Connections: values, Bindings: bindings}
	doc := store.Doc{Kind: "model_settings", ID: workspace, Workspace: workspace, Value: data, Expected: &expected}
	if expected == 0 {
		doc.Expected = nil
		doc.CreateOnly = true
	}
	if err := g.Store.Batch(ctx, []store.Doc{doc}, "model.settings_changed", workspace, map[string]any{"bindings": bindings}); err != nil {
		return Settings{}, err
	}
	g.retireClients(workspace)
	return g.Configuration(ctx, workspace)
}

// Set updates the generation connection. With no connection configured it
// creates one from provider, baseUrl, model and an optional apiKey or apiKeyEnv.
func (g *Gateway) Set(ctx context.Context, workspace string, params map[string]any) (Settings, error) {
	expected, ok := contracts.JSONInteger(params["expectedRevision"])
	if !ok || expected < 0 {
		return Settings{}, errors.New("MODEL_SETTINGS_REVISION_REQUIRED")
	}
	current, err := g.Configuration(ctx, workspace)
	if err != nil {
		return Settings{}, err
	}
	// Compare the editor's snapshot before interpreting a default binding or
	// applying a patch. Configure also checks it atomically at write time.
	if current.Revision != expected {
		return Settings{}, store.ErrConflict
	}

	// Connection-management operations take precedence over the flat edit form. They all funnel into the same atomic Configure write, so a
	// caller never observes a half-updated connection set.
	if boolParam(params, "removeConnection") {
		return g.removeConnection(ctx, workspace, current, strings.TrimSpace(stringParam(params, "connectionId")))
	}
	if bind := strings.TrimSpace(stringParam(params, "bindGenerate")); bind != "" {
		return g.rebind(ctx, workspace, current, GenerateCapability, bind)
	}
	if bind, ok := params["bindDecide"].(string); ok {
		return g.rebind(ctx, workspace, current, DecideCapability, strings.TrimSpace(bind))
	}
	if bind, ok := params["bindVision"].(string); ok {
		return g.rebind(ctx, workspace, current, VisionCapability, strings.TrimSpace(bind))
	}
	id := strings.TrimSpace(stringParam(params, "connectionId"))
	if boolParam(params, "newConnection") || (id == "" && len(current.Connections) == 0) {
		if id != "" {
			return Settings{}, errors.New("MODEL_CONNECTION_ID_ASSIGNED_BY_ENGINE")
		}
		return g.addConnection(ctx, workspace, current, params)
	}
	if id == "" {
		id = current.Bindings[GenerateCapability]
		if id == "" {
			id = current.Connections[0].ConnectionID
		}
	}
	index := connectionIndex(current.Connections, id)
	if index < 0 {
		return Settings{}, errors.New("MODEL_CONNECTION_UNKNOWN")
	}
	if err := applyFlatUpdates(&current.Connections[index], params); err != nil {
		return Settings{}, err
	}
	return g.Configure(ctx, workspace, expected, current.Connections, current.Bindings)
}

func connectionIndex(connections []Config, id string) int {
	for index, connection := range connections {
		if connection.ConnectionID == id {
			return index
		}
	}
	return -1
}

func boolParam(params map[string]any, key string) bool {
	value, _ := params[key].(bool)
	return value
}

// rebind points one capability at an existing connection. The connection must
// support the capability; nothing else about the settings document changes.
func (g *Gateway) rebind(ctx context.Context, workspace string, current Settings, capability, connectionID string) (Settings, error) {
	if connectionID != "" && connectionIndex(current.Connections, connectionID) < 0 {
		return Settings{}, errors.New("MODEL_CONNECTION_UNKNOWN")
	}
	bindings := map[string]string{}
	for key, value := range current.Bindings {
		bindings[key] = value
	}
	if connectionID == "" {
		delete(bindings, capability)
	} else {
		bindings[capability] = connectionID
	}
	return g.Configure(ctx, workspace, current.Revision, current.Connections, bindings)
}

// Sessions persist connection IDs. Never recycle a deleted ID, including
// when creating the first connection via the flat form.
func (g *Gateway) addConnection(ctx context.Context, workspace string, current Settings, params map[string]any) (Settings, error) {
	var connection Config
	if err := applyFlatUpdates(&connection, params); err != nil {
		return Settings{}, err
	}
	if connection.Provider == "" || connection.Endpoint == "" || connection.Model == "" {
		return Settings{}, errors.New("MODEL_CONNECTION_PARAMETERS_REQUIRED")
	}
	connection.ConnectionID = store.ID(connection.Provider)
	if len(current.Connections) == 0 {
		current.Bindings = capabilityBindings(connection)
	}
	current.Connections = append(current.Connections, connection)
	return g.Configure(ctx, workspace, current.Revision, current.Connections, current.Bindings)
}

// applyFlatUpdates writes the flat provider/baseUrl/model/reasoning/key
// params into connection. Changing the endpoint or provider invalidates the
// stored credential: a key minted for one service must never be presented to
// another, so unless the same write supplies a replacement the key is dropped
// and apiKeySet flips false, forcing the operator to re-enter it knowingly.
func applyFlatUpdates(connection *Config, params map[string]any) error {
	endpointBefore := connection.Endpoint
	providerBefore := connection.Provider
	if value, ok := params["provider"].(string); ok && value != "" {
		provider := strings.ToLower(strings.TrimSpace(value))
		protocol, ok := providerProtocol(provider)
		if !ok || !supports(protocol, GenerateCapability) {
			return errors.New("MODEL_PROTOCOL_UNSUPPORTED")
		}
		connection.Provider = provider
		connection.Protocol = protocol
	}
	if value := strings.TrimSpace(stringParam(params, "model")); value != "" {
		connection.Model = value
	}
	if value := strings.TrimSpace(stringParam(params, "baseUrl")); value != "" {
		connection.Endpoint = value
	}
	if value, ok := params["reasoning"].(string); ok {
		connection.ReasoningEffort = value
	}
	if connection.Endpoint != endpointBefore || connection.Provider != providerBefore {
		connection.Headers = nil
		connection.APIKey = ""
		connection.APIKeyEnv = ""
	}
	if key := strings.TrimSpace(stringParam(params, "apiKey")); key != "" {
		connection.APIKey, connection.APIKeyEnv = key, ""
	}
	if name := strings.TrimSpace(stringParam(params, "apiKeyEnv")); name != "" {
		connection.APIKey, connection.APIKeyEnv = "", name
	}
	return nil
}

// removeConnection drops the named connection. Removing a connection any
// capability still binds would strand the binding, so it is refused.
func (g *Gateway) removeConnection(ctx context.Context, workspace string, current Settings, connectionID string) (Settings, error) {
	index := connectionIndex(current.Connections, connectionID)
	if connectionID == "" || index < 0 {
		return Settings{}, errors.New("MODEL_CONNECTION_UNKNOWN")
	}
	for capability, bound := range current.Bindings {
		if bound == connectionID {
			return Settings{}, fmt.Errorf("MODEL_CONNECTION_IN_USE: %s binds it", capability)
		}
	}
	connections := append([]Config{}, current.Connections[:index]...)
	connections = append(connections, current.Connections[index+1:]...)
	return g.Configure(ctx, workspace, current.Revision, connections, current.Bindings)
}

func capabilityBindings(connection Config) map[string]string {
	return map[string]string{GenerateCapability: connection.ConnectionID}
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

type mainConnectionKey struct{}

func WithMainConnection(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, mainConnectionKey{}, id)
}

func (g *Gateway) Start(ctx context.Context, workspace, capability string) (Config, error) {
	if capability != GenerateCapability && capability != DecideCapability && capability != VisionCapability {
		return Config{}, errors.New("MODEL_CAPABILITY_INVALID")
	}
	settings, err := g.Configuration(ctx, workspace)
	if err != nil {
		return Config{}, err
	}
	id := settings.ConnectionID(ctx, capability)
	for _, connection := range settings.Connections {
		if id != "" && connection.ConnectionID == id {
			if !supports(connection.Protocol, capability) {
				return Config{}, errors.New("MODEL_CAPABILITY_BINDING_INVALID")
			}
			return connection, nil
		}
	}
	return Config{}, errors.New("MODEL_CAPABILITY_NOT_CONFIGURED")
}

// ConnectionID resolves the workspace role with the current session override.
func (settings Settings) ConnectionID(ctx context.Context, capability string) string {
	id, _ := ctx.Value(mainConnectionKey{}).(string)
	if id == "" {
		id = settings.Bindings[GenerateCapability]
	} else if connectionIndex(settings.Connections, id) < 0 {
		// A dedicated role must not resume a session whose main connection is gone.
		return ""
	}
	if dedicated := settings.Bindings[capability]; capability != GenerateCapability && dedicated != "" {
		id = dedicated
	}
	return id
}
