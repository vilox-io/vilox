package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) PlanProxyRoute(ctx context.Context, device contracts.Device, host string, port int64) (map[string]string, error) {
	return p.PlanHostRoute(ctx, device, host, port)
}
func (p *Provider) OpenProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	return p.OpenHostRoute(ctx, proxyroute.HostBinding(route))
}
func (p *Provider) CloseProxyRoute(ctx context.Context, route proxyroute.Route, current contracts.Device, beforeDispatch func() error) (string, error) {
	return p.closeHostRoute(ctx, proxyroute.HostBinding(route), &current, beforeDispatch)
}
func (p *Provider) ConfirmProxyRouteAbsent(ctx context.Context, route proxyroute.Route) (string, error) {
	return p.ConfirmHostRouteAbsent(ctx, proxyroute.HostBinding(route))
}
func (p *Provider) VerifyProxyRoute(ctx context.Context, route proxyroute.Route) error {
	return p.VerifyHostRoute(ctx, proxyroute.HostBinding(route))
}
func (p *Provider) ProxyPorts(ctx context.Context, device contracts.Device) (map[int]bool, error) {
	return p.HostRoutePorts(ctx, device)
}
