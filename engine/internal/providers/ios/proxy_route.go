package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) PlanHostRoute(_ context.Context, device contracts.Device, _ string, devicePort int64) (map[string]string, error) {
	if _, _, err := iosTarget(device); err != nil {
		return nil, err
	}
	if devicePort != 0 {
		return nil, devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return proxyroute.DirectPlan(), nil
}

func (p *Provider) OpenHostRoute(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind != "direct" {
		return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return devicehostroute.Proof("direct-route-declared", route), nil
}

func (p *Provider) CloseHostRoute(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind != "direct" {
		return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
}

func (p *Provider) VerifyHostRoute(_ context.Context, route devicehostroute.Binding) error {
	if route.Kind != "direct" {
		return devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return nil
}

func (p *Provider) ConfirmHostRouteAbsent(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind != "direct" {
		return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
}
