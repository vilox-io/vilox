package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

// version reports the CLI build first; when an Engine owns the state
// directory, its version rides along so CLI/daemon drift is visible in one
// place. A missing or unreachable Engine is not an error: version is a local
// fact command.
func versionCommand(root, socket string) int {
	out := map[string]any{
		"version":         buildVersion,
		"protocolVersion": contracts.ProtocolVersion,
		"schemaHash":      contracts.SchemaHash,
	}
	if socket == "" {
		socket = client.Socket(root)
	}
	paths, pathsErr := runtimecontrol.DefaultPaths()
	if pathsErr == nil {
		var active runtimecontrol.Installed
		if readErr := paths.Read("active", &active); readErr == nil {
			out["runtime"] = map[string]any{
				"version":        active.Version,
				"buildId":        active.BuildID,
				"installationId": active.InstallationID,
			}
		}
	}
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, connectErr := runtimecontrol.Connect(ctx, launch, false)
	if connectErr != nil {
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return 0
	}
	defer c.HTTP.CloseIdleConnections()
	body, callErr := c.Call(ctx, "engine.status", "", map[string]any{})
	if callErr != nil {
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return 0
	}
	var daemon struct {
		PID             int    `json:"pid"`
		Phase           string `json:"phase"`
		Version         string `json:"version"`
		BuildID         string `json:"buildId"`
		ProtocolVersion string `json:"protocolVersion"`
		SchemaHash      string `json:"schemaHash"`
		StartedAt       string `json:"startedAt"`
	}
	if json.Unmarshal(body, &daemon) == nil {
		out["daemon"] = map[string]any{
			"pid":             daemon.PID,
			"phase":           daemon.Phase,
			"version":         daemon.Version,
			"buildId":         daemon.BuildID,
			"protocolVersion": daemon.ProtocolVersion,
			"schemaHash":      daemon.SchemaHash,
			"startedAt":       daemon.StartedAt,
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	return 0
}
