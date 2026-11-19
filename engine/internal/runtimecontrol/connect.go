package runtimecontrol

import (
	"context"
	"errors"
	"os"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/payload"
)

// ErrEngineClosing marks a live instance whose admission is closing. Connect
// still permits server-authorized reads and cleanup against its exact identity.
var ErrEngineClosing = errors.New("ENGINE_CLOSING")

// Connect verifies the registry and live instance before returning the operator
// client. Auto-start can replace a proven exited process with the same installed
// payload. A live or unconfirmed process and an explicit stop are respected.
func Connect(ctx context.Context, launch Launch, start bool) (*client.Client, error) {
	var status Status
	var err error
	if start {
		status, err = launch.EnsureStarted(ctx)
	} else {
		status, err = launch.ReadStatus(ctx)
	}
	if err != nil {
		// Connecting does not reopen admission. A verified live instance still
		// owns its resources while closing; the server decides which RPCs enter.
		if !start || !errors.Is(err, ErrEngineClosing) || status.Phase != "closing" && status.Phase != "needs_attention" {
			return nil, err
		}
		// EnsureStarted returns before checking the active payload in this phase.
		manifestPath := launch.Payload
		if manifestPath == "" && launch.Binary == "" {
			var installed Installed
			if err = launch.Paths.Read("active", &installed); err == nil {
				manifestPath = installed.Manifest
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		if manifestPath != "" {
			manifest, err := payload.Load(manifestPath)
			if err != nil {
				return nil, err
			}
			if manifest.InstallationID == "" || manifest.InstallationID != status.PayloadID {
				return nil, errors.New("RUNTIME_PAYLOAD_CONFLICT")
			}
		}
	}
	if status.Phase == "stopped" {
		return nil, errors.New("ENGINE_STOPPED")
	}
	if status.Phase != "ready" && status.Phase != "closing" && status.Phase != "needs_attention" {
		return nil, ErrEngineClosing
	}
	var record Instance
	if err := launch.Paths.Read("instance", &record); err != nil {
		return nil, err
	}
	if record.RuntimeID != status.RuntimeID || record.StoreID != status.StoreID || record.StateRoot != status.StateRoot || record.Socket != status.Socket || record.OperatorSocket != status.OperatorSocket || record.PID != status.PID || record.PayloadID != status.PayloadID || record.ProtocolVersion != status.ProtocolVersion || record.SchemaHash != status.SchemaHash {
		return nil, errors.New("RUNTIME_IDENTITY_MISMATCH")
	}
	if launch.Socket != "" && launch.Socket != status.Socket {
		return nil, errors.New("RUNTIME_SOCKET_CONFLICT")
	}
	c := client.New(status.OperatorSocket, "")
	c.RestrictedSocket = status.Socket
	return c, nil
}
