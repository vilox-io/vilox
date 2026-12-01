package android

import (
	"context"
	"errors"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) HostRoutePorts(ctx context.Context, device contracts.Device) (map[int]bool, error) {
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

func (p *Provider) PlanHostRoute(ctx context.Context, device contracts.Device, hostAddress string, devicePort int64) (map[string]string, error) {
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	transport, err := p.pinLifecycleTransport(ctx, device)
	if err != nil {
		return nil, err
	}
	host, err := proxyroute.TCPPort(hostAddress)
	if err != nil || devicePort < 1024 || devicePort > 65535 {
		return nil, devicehostroute.Reject("ANDROID_PROXY_REVERSE_PORT_INVALID")
	}
	return map[string]string{"transportId": transport.id, "identity": transport.identity, "deviceNode": "tcp:" + strconv.FormatInt(devicePort, 10), "hostNode": host, "direction": "reverse"}, nil
}

func androidReverseInventory(ctx context.Context, transport *lifecycleTransport) ([]proxyroute.Mapping, error) {
	raw, err := transport.run(ctx, []string{"reverse", "--list"}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if len(raw) >= 4<<20 {
		return nil, errors.New("ANDROID_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.ADBReverseInventory(raw)
}

func (p *Provider) proxyTransport(ctx context.Context, route devicehostroute.Binding) (*lifecycleTransport, string, string, error) {
	transport, device, host, err := p.proxyBinding(route)
	if err != nil {
		return nil, "", "", err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, "", "", err
	}
	return transport, device, host, nil
}

func (p *Provider) proxyBinding(route devicehostroute.Binding) (*lifecycleTransport, string, string, error) {
	metadata := route.Metadata
	id, idErr := strconv.ParseUint(metadata["transportId"], 10, 64)
	if _, err := identityKind(metadata["identity"]); err != nil {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.DeviceAddress)
	if err != nil || deviceErr != nil || idErr != nil || id == 0 || strconv.FormatUint(id, 10) != metadata["transportId"] || metadata["hostNode"] != host || metadata["deviceNode"] != device || metadata["direction"] != "reverse" || route.PlatformIdentityRef != metadata["identity"] {
		return nil, "", "", errors.New("ANDROID_PROXY_REVERSE_OWNER_INVALID")
	}
	return &lifecycleTransport{provider: p, id: metadata["transportId"], target: route.DebugTarget, identity: metadata["identity"]}, device, host, nil
}

func (p *Provider) OpenHostRoute(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-declared", route), nil
	}
	transport, device, host, err := p.proxyTransport(ctx, route)
	if err != nil {
		return "", &devicehostroute.Error{Code: "ANDROID_PROXY_REVERSE_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	if _, err := transport.run(ctx, []string{"reverse", "--no-rebind", device, host}, 10*time.Second); err != nil {
		return "", err
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	return devicehostroute.Proof("adb-reverse-ready", route), nil
}

func (p *Provider) CloseHostRoute(ctx context.Context, route devicehostroute.Binding) (string, error) {
	return p.closeHostRoute(ctx, route, nil, nil)
}

func (p *Provider) androidTargetConnected(ctx context.Context, target string) (bool, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return false, err
	}
	rows, err := adbInventory(raw)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.target == target && row.state == "device" {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) androidReverseList(ctx context.Context, target string) ([]proxyroute.Mapping, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", target, "reverse", "--list"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	if len(raw) >= 4<<20 {
		return nil, errors.New("ANDROID_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.ADBReverseInventory(raw)
}

func (p *Provider) closeHostRoute(ctx context.Context, route devicehostroute.Binding, _ *contracts.Device, _ func() error) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	device, err := proxyroute.TCPPort(route.DeviceAddress)
	if err != nil {
		return "", err
	}
	host, err := proxyroute.TCPPort(route.HostAddress)
	if err != nil {
		return "", err
	}
	connected, err := p.androidTargetConnected(ctx, route.DebugTarget)
	if err != nil {
		return "", err
	}
	if !connected {
		return devicehostroute.Proof("adb-reverse-device-absent", route), nil
	}
	var removalErr error
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", route.DebugTarget, "reverse", "--remove", device}, Timeout: 10 * time.Second}); err != nil {
		removalErr = err
	}
	mappings, err := p.androidReverseList(ctx, route.DebugTarget)
	if err != nil {
		return "", errors.Join(removalErr, err)
	}
	found, err := proxyroute.ReverseMatch(mappings, "", device, host)
	if err != nil {
		return "", errors.Join(removalErr, err)
	}
	if found {
		return "", errors.Join(removalErr, errors.New("ANDROID_PROXY_REVERSE_STILL_PRESENT"))
	}
	return devicehostroute.Proof("adb-reverse-absent", route), nil
}

func (p *Provider) ConfirmHostRouteAbsent(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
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
		return "", errors.New("ANDROID_PROXY_REVERSE_STILL_PRESENT")
	}
	if err := transport.verify(ctx); err != nil {
		return "", err
	}
	return devicehostroute.Proof("adb-reverse-absent-readonly", route), nil
}

func (p *Provider) VerifyHostRoute(ctx context.Context, route devicehostroute.Binding) error {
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
