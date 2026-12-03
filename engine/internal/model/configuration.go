package model

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

const (
	GenerateCapability = "generate"
	AssistCapability   = "assist"
	DecideCapability   = "decide"
	VisionCapability   = "vision"
	ReadTextCapability = "readText"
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
	case "openai-responses":
		return capability == GenerateCapability || capability == AssistCapability || capability == VisionCapability || capability == ReadTextCapability || capability == DecideCapability
	case "chat-completions", "anthropic-messages":
		return capability == GenerateCapability || capability == AssistCapability || capability == VisionCapability || capability == ReadTextCapability
	case "rapidocr-api":
		return capability == ReadTextCapability
	case "openai-decisions", "typesafe-systemone":
		return capability == DecideCapability
	default:
		return false
	}
}

// Configure replaces a reviewed settings revision atomically, including its
// capability assignments. There is no partial save-then-bind state.
func (g *Gateway) Configure(ctx context.Context, workspace string, params map[string]any) (Settings, error) {
	if err := contracts.Validate("method:model.configure", params); err != nil {
		return Settings{}, err
	}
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
		if !supports(connection.Protocol, GenerateCapability) && !supports(connection.Protocol, DecideCapability) && !supports(connection.Protocol, ReadTextCapability) {
			return Settings{}, errors.New("MODEL_PROTOCOL_UNSUPPORTED")
		}
		if connection.OutputTokenLimit != 0 && connection.Protocol != "anthropic-messages" {
			return Settings{}, errors.New("MODEL_OUTPUT_TOKEN_LIMIT_UNSUPPORTED")
		}
		if connection.ExperimentalImages && connection.Protocol != "typesafe-systemone" {
			return Settings{}, errors.New("MODEL_EXPERIMENTAL_IMAGES_UNSUPPORTED")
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

func (g *Gateway) Start(ctx context.Context, workspace, capability string) (Config, *Session, error) {
	if capability != GenerateCapability && capability != AssistCapability && capability != DecideCapability && capability != VisionCapability && capability != ReadTextCapability {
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
