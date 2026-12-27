package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

// version reports the CLI build first; when an Engine owns the state
// directory, its version rides along so CLI/daemon drift is visible in one
// place. A missing or unreachable Engine is not an error: version is a local
// fact command.
func versionCommand(launch runtimecontrol.Launch) int {
	out := map[string]any{
		"version":         buildVersion,
		"protocolVersion": contracts.ProtocolVersion,
		"schemaHash":      contracts.SchemaHash,
	}
	var active runtimecontrol.Installed
	if readErr := launch.Paths.Read("active", &active); readErr == nil {
		out["runtime"] = map[string]any{
			"version":        active.Version,
			"buildId":        active.BuildID,
			"installationId": active.InstallationID,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	daemon, err := launch.ReadStatus(ctx)
	if errors.Is(err, runtimecontrol.ErrStateMismatch) {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if err == nil && (daemon.Phase == "ready" || daemon.Phase == "closing") {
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
