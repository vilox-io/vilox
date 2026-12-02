package ios

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (p *Provider) NetworkInterfaces(ctx context.Context, d contracts.Device) ([]contracts.NativeNetworkInterface, error) {
	agent, err := p.Registry.Get(d)
	if err != nil {
		return nil, err
	}
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return nil, err
	}
	if hello.NetworkInterfaces.Status != "available" {
		return nil, errors.New("NATIVE_NETWORK_INTERFACES_UNAVAILABLE")
	}
	return hello.NetworkInterfaces.Interfaces, nil
}
