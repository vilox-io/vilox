package runtimecontrol

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/internal/client"
)

// ErrEngineClosing marks a live instance whose admission is closing.
var ErrEngineClosing = errors.New("ENGINE_CLOSING")

// Connect returns the operator client for the Engine in the state directory.
// An explicit socket is a strict selection: it reuses the instance serving
// it or fails. Starting a fresh process is the lifecycle commands' explicit
// decision, never a side effect of an RPC entry point naming an instance
// that is not up yet.
func Connect(ctx context.Context, launch Launch, start bool) (*client.Client, error) {
	var status Status
	var err error
	if start && !launch.ExplicitSocket() {
		status, err = launch.EnsureStarted(ctx)
	} else {
		status, err = launch.ReadStatus(ctx)
	}
	if err != nil {
		return nil, err
	}
	return launch.ClientFor(status)
}

// ClientFor uses a validated ReadStatus or Start result. A caller inspecting
// that status and then issuing a command must not reselect the registry.
func (launch Launch) ClientFor(status Status) (*client.Client, error) {
	if status.Phase == "stopped" {
		return nil, errors.New("ENGINE_STOPPED")
	}
	if status.Phase != "ready" && status.Phase != "closing" {
		return nil, ErrEngineClosing
	}
	// The CLI is an operator caller. The socket selects the instance and the
	// client always speaks on its operator endpoint; worker and program
	// callers get the restricted path separately through RestrictedSocket.
	endpoint := status.OperatorSocket
	if launch.ExplicitSocket() {
		endpoint = launch.operatorEndpoint()
	}
	c := client.New(endpoint, "")
	c.RestrictedSocket = status.Socket
	return c, nil
}
