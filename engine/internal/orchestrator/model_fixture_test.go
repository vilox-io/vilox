package orchestrator

import (
	"context"

	"dev.vilox/engine/internal/model"
)

// Test setup uses the same atomic connection/binding contract as Studio.
func configureModelConnection(ctx context.Context, gateway *model.Gateway, workspace string, connection model.Config, capabilities ...string) (model.Config, error) {
	settings, err := gateway.Configuration(ctx, workspace)
	if err != nil {
		return model.Config{}, err
	}
	connection.WorkspaceID = workspace
	replaced := false
	for index, item := range settings.Connections {
		if item.ConnectionID == connection.ConnectionID {
			settings.Connections[index] = connection
			replaced = true
			break
		}
	}
	if !replaced {
		settings.Connections = append(settings.Connections, connection)
	}
	for _, capability := range capabilities {
		settings.Bindings[capability] = connection.ConnectionID
	}
	_, err = gateway.Configure(ctx, workspace, map[string]any{"expectedRevision": settings.Revision, "connections": settings.Connections, "bindings": settings.Bindings})
	return connection, err
}
