package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strconv"
	"time"
)

func (p *Provider) PlanProxyRoute(ctx context.Context, device contracts.Device, hostAddress string, devicePort int64) (map[string]string, error) {
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	if err := p.verifyDeviceIdentity(ctx, device); err != nil {
		return nil, err
	}
	boot, err := p.Boot(ctx, device)
	if err != nil || device.BootIdentity != "" && boot != device.BootIdentity {
		return nil, proxyroute.Reject("HARMONY_PROXY_REVERSE_BOOT_UNCONFIRMED")
	}
	host, err := proxyroute.TCPPort(hostAddress)
	if err != nil || devicePort < 1024 || devicePort > 65535 {
		return nil, proxyroute.Reject("HARMONY_PROXY_REVERSE_PORT_INVALID")
	}
	remote := "tcp:" + strconv.FormatInt(devicePort, 10)
	mappings, err := p.proxyInventory(ctx, device.DebugTarget)
	if err != nil {
		return nil, err
	}
	found, err := proxyroute.ReverseMatch(mappings, device.DebugTarget, remote, host)
	if err != nil || found || proxyroute.HDCUnambiguous(mappings, device.DebugTarget, remote, host) != nil {
		return nil, proxyroute.Reject("HARMONY_PROXY_REVERSE_ALREADY_PRESENT")
	}
	return map[string]string{"target": device.DebugTarget, "boot": boot, "deviceNode": remote, "hostNode": host, "direction": "reverse"}, nil
}

func (p *Provider) proxyInventory(ctx context.Context, target string) ([]proxyroute.Mapping, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "ls"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	// Run bounds stdout at 4 MiB; even a syntactically complete prefix is not
	// the complete mapping inventory required for an absence receipt.
	if len(raw) >= 4<<20 {
		return nil, errors.New("HARMONY_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.HDCInventory(raw)
}

func (p *Provider) verifyProxyRoute(ctx context.Context, route proxyroute.Route) (string, string, error) {
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.ProxyAddress)
	if err != nil || deviceErr != nil || route.Metadata["hostNode"] != host || route.Metadata["deviceNode"] != device || route.Metadata["direction"] != "reverse" || route.Metadata["target"] != route.DebugTarget || !bootUUID.MatchString(route.Metadata["boot"]) || route.BootIdentity != "" && route.BootIdentity != route.Metadata["boot"] {
		return "", "", errors.New("HARMONY_PROXY_REVERSE_OWNER_INVALID")
	}
	target := proxyroute.Device(route)
	if err := p.verifyDeviceIdentity(ctx, target); err != nil {
		return "", "", err
	}
	if boot, err := p.Boot(ctx, target); err != nil || boot != route.Metadata["boot"] {
		return "", "", errors.New("HARMONY_PROXY_REVERSE_BOOT_CHANGED")
	}
	return device, host, nil
}

func (p *Provider) OpenProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-declared", route), nil
	}
	device, host, err := p.verifyProxyRoute(ctx, route)
	if err != nil {
		return "", proxyroute.Reject("HARMONY_PROXY_REVERSE_TARGET_CHANGED")
	}
	mappings, err := p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", proxyroute.Reject("HARMONY_PROXY_REVERSE_INVENTORY_UNAVAILABLE")
	}
	found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host)
	if err != nil || found || proxyroute.HDCUnambiguous(mappings, route.DebugTarget, device, host) != nil {
		return "", proxyroute.Reject("HARMONY_PROXY_REVERSE_ALREADY_PRESENT")
	}
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", route.DebugTarget, "rport", device, host}, Timeout: 10 * time.Second}); err != nil {
		return "", err
	}
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", err
	}
	mappings, err = p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil || !found {
		return "", errors.New("HARMONY_PROXY_REVERSE_READBACK_UNCONFIRMED")
	}
	return proxyroute.Proof("hdc-reverse-ready", route), nil
}

func (p *Provider) CloseProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-descriptor-retired", route), nil
	}
	device, host, err := p.verifyProxyRoute(ctx, route)
	if err != nil {
		return "", err
	}
	mappings, err := p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", err
	}
	found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host)
	if err != nil {
		return "", err
	}
	if found {
		if err := proxyroute.HDCUnambiguous(mappings, route.DebugTarget, device, host); err != nil {
			return "", err
		}
		_, _ = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", route.DebugTarget, "fport", "rm", device, host}, Timeout: 10 * time.Second})
		if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
			return "", err
		}
		mappings, err = p.proxyInventory(ctx, route.DebugTarget)
		if err != nil {
			return "", err
		}
		if remains, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil || remains {
			return "", errors.New("HARMONY_PROXY_REVERSE_REMOVAL_UNCONFIRMED")
		}
	}
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", err
	}
	return proxyroute.Proof("hdc-reverse-absent", route), nil
}

func (p *Provider) ConfirmProxyRouteAbsent(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-descriptor-retired", route), nil
	}
	device, host, err := p.verifyProxyRoute(ctx, route)
	if err != nil {
		return "", err
	}
	mappings, err := p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil {
		return "", err
	} else if found {
		return "", errors.New("HARMONY_PROXY_REVERSE_STILL_PRESENT")
	}
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", err
	}
	return proxyroute.Proof("hdc-reverse-absent-readonly", route), nil
}

func (p *Provider) VerifyProxyRoute(ctx context.Context, route proxyroute.Route) error {
	if route.Kind == "direct" {
		return nil
	}
	device, host, err := p.verifyProxyRoute(ctx, route)
	if err != nil {
		return err
	}
	mappings, err := p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return err
	}
	if found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil || !found {
		return errors.New("HARMONY_PROXY_REVERSE_UNCONFIRMED")
	}
	_, _, err = p.verifyProxyRoute(ctx, route)
	return err
}
