package providers

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
)

// DeviceEndpointOpener exposes one device-side TCP service through a
// host-local address for a single plugin invocation.
type DeviceEndpointOpener interface {
	OpenDeviceEndpoint(ctx context.Context, d contracts.Device, port int) (string, func(context.Context) error, error)
}
