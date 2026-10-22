package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) PlanProxyRoute(_ context.Context, device contracts.Device, _ string, devicePort int64) (map[string]string, error) {
	if _, _, err := iosTarget(device); err != nil {
		return nil, err
	}
	if devicePort != 0 {
		return nil, proxyroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return proxyroute.DirectPlan(), nil
}

func (p *Provider) OpenProxyRoute(_ context.Context, route proxyroute.Route) (string, error) {
	if route.Kind != "direct" {
		return "", proxyroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return proxyroute.Proof("direct-route-declared", route), nil
}

func (p *Provider) CloseProxyRoute(_ context.Context, route proxyroute.Route) (string, error) {
	if route.Kind != "direct" {
		return "", proxyroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return proxyroute.Proof("direct-route-descriptor-retired", route), nil
}

func (p *Provider) VerifyProxyRoute(_ context.Context, route proxyroute.Route) error {
	if route.Kind != "direct" {
		return proxyroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return nil
}

func (p *Provider) ConfirmProxyRouteAbsent(_ context.Context, route proxyroute.Route) (string, error) {
	if route.Kind != "direct" {
		return "", proxyroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return proxyroute.Proof("direct-route-descriptor-retired", route), nil
}
