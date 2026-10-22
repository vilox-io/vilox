package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) PlanProxyRoute(ctx context.Context, device contracts.Device, hostAddress string, devicePort int64) (map[string]string, error) {
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	transport, err := p.pinLifecycleTransport(ctx, device)
	if err != nil {
		return nil, err
	}
	// Manual capture does not require a native control preparation. Pin a real
	// kernel boot fact here so a later ADB transport reuse cannot inherit this
	// route merely because the hardware serial is unchanged.
	boot, err := transport.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	if err != nil || !bootUUID.MatchString(strings.ToLower(strings.TrimSpace(string(boot)))) {
		return nil, proxyroute.Reject("ANDROID_PROXY_REVERSE_BOOT_UNCONFIRMED")
	}
	observedBoot := strings.ToLower(strings.TrimSpace(string(boot)))
	if device.BootIdentity != "" && device.BootIdentity != observedBoot {
		return nil, proxyroute.Reject("ANDROID_PROXY_REVERSE_BOOT_CHANGED")
	}
	transport.boot = observedBoot
	host, err := proxyroute.TCPPort(hostAddress)
	if err != nil || devicePort < 1024 || devicePort > 65535 {
		return nil, proxyroute.Reject("ANDROID_PROXY_REVERSE_PORT_INVALID")
	}
	remote := "tcp:" + strconv.FormatInt(devicePort, 10)
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return nil, err
	}
	found, err := proxyroute.ReverseMatch(mappings, "", remote, host)
	if err != nil || found {
		return nil, proxyroute.Reject("ANDROID_PROXY_REVERSE_ALREADY_PRESENT")
	}
	return map[string]string{"transportId": transport.id, "serial": transport.serial, "boot": transport.boot, "deviceNode": remote, "hostNode": host, "direction": "reverse"}, nil
}

func androidReverseInventory(ctx context.Context, transport *lifecycleTransport) ([]proxyroute.Mapping, error) {
	raw, err := transport.run(ctx, []string{"reverse", "--list"}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	// Run bounds stdout at 4 MiB. A line-aligned truncation must not become
	// evidence that a mapping later in the full inventory was absent.
	if len(raw) >= 4<<20 {
		return nil, errors.New("ANDROID_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.ADBReverseInventory(raw)
}

func (p *Provider) proxyTransport(ctx context.Context, route proxyroute.Route) (*lifecycleTransport, string, string, error) {
	metadata := route.Metadata
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.ProxyAddress)
	if err != nil || deviceErr != nil || metadata["hostNode"] != host || metadata["deviceNode"] != device || metadata["direction"] != "reverse" || metadata["transportId"] == "" || route.PlatformIdentityRef != "android:"+metadata["serial"] || !bootUUID.MatchString(metadata["boot"]) || route.BootIdentity != "" && route.BootIdentity != metadata["boot"] {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	transport := &lifecycleTransport{provider: p, id: metadata["transportId"], serial: metadata["serial"], boot: metadata["boot"]}
	if err := transport.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return transport, device, host, nil
}

func (p *Provider) OpenProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-declared", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", proxyroute.Reject("ANDROID_PROXY_REVERSE_TARGET_CHANGED")
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", proxyroute.Reject("ANDROID_PROXY_REVERSE_INVENTORY_UNAVAILABLE")
	}
	found, err := proxyroute.ReverseMatch(mappings, "", device, host)
	if err != nil || found {
		return "", proxyroute.Reject("ANDROID_PROXY_REVERSE_ALREADY_PRESENT")
	}
	if _, err := transport.run(ctx, []string{"reverse", "--no-rebind", device, host}, 10*time.Second); err != nil {
		return "", err
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	mappings, err = androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || !found {
		return "", errors.New("ANDROID_PROXY_REVERSE_READBACK_UNCONFIRMED")
	}
	return proxyroute.Proof("adb-reverse-ready", route), nil
}

func (p *Provider) CloseProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-descriptor-retired", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", err
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	found, err := proxyroute.ReverseMatch(mappings, "", device, host)
	if err != nil {
		return "", err
	}
	if found {
		_, _ = transport.run(ctx, []string{"reverse", "--remove", device}, 10*time.Second)
		if err := transport.verify(ctx); err != nil {
			return "", err
		}
		mappings, err = androidReverseInventory(ctx, transport)
		if err != nil {
			return "", err
		}
		if remains, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || remains {
			return "", errors.New("ANDROID_PROXY_REVERSE_REMOVAL_UNCONFIRMED")
		}
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	return proxyroute.Proof("adb-reverse-absent", route), nil
}

func (p *Provider) ConfirmProxyRouteAbsent(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-descriptor-retired", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", err
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil {
		return "", err
	} else if found {
		return "", errors.New("ANDROID_PROXY_REVERSE_STILL_PRESENT")
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	return proxyroute.Proof("adb-reverse-absent-readonly", route), nil
}

func (p *Provider) VerifyProxyRoute(ctx context.Context, route proxyroute.Route) error {
	if route.Kind == "direct" {
		return nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return err
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return err
	}
	if found, err := proxyroute.ReverseMatch(mappings, "", device, host); err != nil || !found {
		return errors.New("ANDROID_PROXY_REVERSE_UNCONFIRMED")
	}
	return transport.verify(ctx)
}
