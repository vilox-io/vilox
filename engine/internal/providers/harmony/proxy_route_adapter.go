package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
)

func (p *Provider) PlanProxyRoute(ctx context.Context, device contracts.Device, host string, port int64) (map[string]string, error) {
	return p.PlanHostRoute(ctx, device, host, port)
}
func (p *Provider) OpenProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	return p.OpenHostRoute(ctx, proxyroute.HostBinding(route))
}
func (p *Provider) CloseProxyRoute(ctx context.Context, route proxyroute.Route, current contracts.Device, beforeDispatch func() error) (string, error) {
	verifyBoot := func() error {
		boot, err := p.bootFromNative(ctx, current, true)
		if err != nil {
			return err
		}
		if boot != route.BootIdentity {
			return errors.New("HARMONY_PROXY_REVERSE_BOOT_CHANGED")
		}
		return nil
	}
	dispatched := false
	proof, err := p.closeHostRoute(ctx, proxyroute.HostBinding(route), func() error {
		if err := verifyBoot(); err != nil {
			return err
		}
		if err := beforeDispatch(); err != nil {
			return err
		}
		dispatched = true
		return nil
	})
	if err == nil && dispatched {
		err = verifyBoot()
	}
	return proof, err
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
