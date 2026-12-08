package ios

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
)

// iOS capture never sets a device proxy programmatically: simulators use the
// Mac system proxy set by Netplane, and physical devices use the user's manual
// Wi-Fi proxy. Nothing is set here, so nothing needs clearing.
func (p *Provider) SetDeviceProxy(context.Context, contracts.Device, string) error {
	return nil
}

func (p *Provider) ClearDeviceProxy(context.Context, contracts.Device) error {
	return nil
}
