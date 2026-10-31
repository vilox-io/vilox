package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) ProxyPorts(ctx context.Context, device contracts.Device) (map[int]bool, error) {
	transport, err := p.pinLifecycleTransport(ctx, device)
	if err != nil {
		return nil, err
	}
	raw, err := transport.shell(ctx, []string{"cat", "/proc/net/tcp", "/proc/net/tcp6"})
	if err != nil {
		return nil, err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, err
	}
	return proxyroute.TCPPorts(raw)
}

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
	return map[string]string{"transportId": transport.id, "identity": transport.identity, "boot": transport.boot, "deviceNode": remote, "hostNode": host, "direction": "reverse"}, nil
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
	transport, device, host, err := p.proxyBinding(route)
	if err != nil {
		return nil, "", "", err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return transport, device, host, nil
}

func (p *Provider) proxyBinding(route proxyroute.Route) (*lifecycleTransport, string, string, error) {
	metadata := route.Metadata
	id, idErr := strconv.ParseUint(metadata["transportId"], 10, 64)
	if _, err := identityKind(metadata["identity"]); err != nil {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.ProxyAddress)
	if err != nil || deviceErr != nil || idErr != nil || id == 0 || strconv.FormatUint(id, 10) != metadata["transportId"] || metadata["hostNode"] != host || metadata["deviceNode"] != device || metadata["direction"] != "reverse" || route.PlatformIdentityRef != metadata["identity"] || !bootUUID.MatchString(metadata["boot"]) || route.BootIdentity != "" && route.BootIdentity != metadata["boot"] {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	transport := &lifecycleTransport{provider: p, id: metadata["transportId"], identity: metadata["identity"], boot: metadata["boot"]}
	return transport, device, host, nil
}

// A replacement carrier may inspect absence, but never inherits the original
// route's mutation authority. The stored binding remains unchanged.
func (p *Provider) proxyAbsenceTransport(ctx context.Context, route proxyroute.Route) (*lifecycleTransport, string, string, error) {
	transport, device, host, err := p.proxyBinding(route)
	if err != nil {
		return nil, "", "", err
	}
	if err = transport.verify(ctx); err == nil {
		return transport, device, host, nil
	}
	raw, inventoryErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	present, inventoryErr := preparationTransportPresent(raw, transport.id)
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	if present {
		return nil, "", "", err
	}
	id, inventoryErr := lifecycleTransportID(string(raw), route.DebugTarget)
	if inventoryErr != nil {
		return nil, "", "", inventoryErr
	}
	inspection := &lifecycleTransport{provider: p, id: id, identity: transport.identity}
	if err = inspection.verify(ctx); err != nil {
		return nil, "", "", err
	}
	// The original carrier is gone. Absence is a fact about the same hardware
	// now, not a request to inherit the old boot's removal authority. Pin the
	// observed boot around the inventory; this transport is only used to read.
	rawBoot, err := inspection.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	observedBoot := strings.ToLower(strings.TrimSpace(string(rawBoot)))
	if err != nil || !bootUUID.MatchString(observedBoot) {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_INSPECTION_BOOT_UNCONFIRMED")
	}
	inspection.boot = observedBoot
	if err = inspection.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return inspection, device, host, nil
}

func (p *Provider) OpenProxyRoute(ctx context.Context, route proxyroute.Route) (string, error) {
	if route.Kind == "direct" {
		return proxyroute.Proof("direct-route-declared", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", &proxyroute.Error{Code: "ANDROID_PROXY_REVERSE_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	mappings, err := androidReverseInventory(ctx, transport)
	if err != nil {
		return "", &proxyroute.Error{Code: "ANDROID_PROXY_REVERSE_INVENTORY_UNAVAILABLE", BeforeEffect: true, Cause: err}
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
		return p.ConfirmProxyRouteAbsent(ctx, route)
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
	transport, device, host, err := p.proxyAbsenceTransport(ctx, route)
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
