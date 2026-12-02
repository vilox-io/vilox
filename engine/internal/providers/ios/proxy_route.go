package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) HostRoutePorts(_ context.Context, device contracts.Device) (map[int]bool, error) {
	if _, _, err := iosTarget(device); err != nil {
		return nil, err
	}
	if device.Kind != "simulator" {
		return nil, devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return map[int]bool{}, nil
}

func (p *Provider) PlanHostRoute(_ context.Context, device contracts.Device, _ string, devicePort int64) (map[string]string, error) {
	if _, _, err := iosTarget(device); err != nil {
		return nil, err
	}
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	if device.Kind != "simulator" {
		return nil, devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
	}
	return map[string]string{"direction": "simulator-loopback"}, nil
}

func (p *Provider) OpenHostRoute(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-declared", route), nil
	}
	if route.Kind == "reverse" && route.RuntimeKind == "simulator" {
		return devicehostroute.Proof("simulator-loopback-ready", route), nil
	}
	return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
}

func (p *Provider) CloseHostRoute(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	if route.Kind == "reverse" && route.RuntimeKind == "simulator" {
		return devicehostroute.Proof("simulator-loopback-retired", route), nil
	}
	return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
}

func (p *Provider) VerifyHostRoute(_ context.Context, route devicehostroute.Binding) error {
	if route.Kind == "direct" || route.Kind == "reverse" && route.RuntimeKind == "simulator" {
		return nil
	}
	return devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
}

func (p *Provider) ConfirmHostRouteAbsent(_ context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	if route.Kind == "reverse" && route.RuntimeKind == "simulator" {
		return devicehostroute.Proof("simulator-loopback-retired", route), nil
	}
	return "", devicehostroute.Reject("IOS_PROXY_REVERSE_UNSUPPORTED")
}
