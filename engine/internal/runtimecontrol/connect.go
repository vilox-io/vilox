package runtimecontrol

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/client"
)

// ErrEngineClosing marks a live instance whose admission is closing.
var ErrEngineClosing = errors.New("ENGINE_CLOSING")

// Connect returns the operator client for the Engine in the state directory.
func Connect(ctx context.Context, launch Launch, start bool) (*client.Client, error) {
	var status Status
	var err error
	if start {
		status, err = launch.EnsureStarted(ctx)
	} else {
		status, err = launch.ReadStatus(ctx)
	}
	if err != nil {
		return nil, err
	}
	if status.Phase == "stopped" {
		return nil, errors.New("ENGINE_STOPPED")
	}
	if status.Phase != "ready" && status.Phase != "closing" && status.Phase != "needs_attention" {
		return nil, ErrEngineClosing
	}
	c := client.New(status.OperatorSocket, "")
	c.RestrictedSocket = status.Socket
	return c, nil
}
