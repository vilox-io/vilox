package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"errors"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) HostRoutePorts(ctx context.Context, device contracts.Device) (map[int]bool, error) {
	if err := p.verifyDeviceIdentity(ctx, device); err != nil {
		return nil, err
	}
	raw, err := p.shell(ctx, device, []string{"cat", "/proc/net/tcp", "/proc/net/tcp6"})
	if err != nil {
		return nil, err
	}
	if err := p.verifyDeviceIdentity(ctx, device); err != nil {
		return nil, err
	}
	return proxyroute.TCPPorts(raw)
}

func (p *Provider) PlanHostRoute(ctx context.Context, device contracts.Device, hostAddress string, devicePort int64) (map[string]string, error) {
	if devicePort == 0 {
		return proxyroute.DirectPlan(), nil
	}
	if err := p.verifyDeviceIdentity(ctx, device); err != nil {
		return nil, err
	}
	host, err := proxyroute.TCPPort(hostAddress)
	if err != nil || devicePort < 1024 || devicePort > 65535 {
		return nil, devicehostroute.Reject("HARMONY_PROXY_REVERSE_PORT_INVALID")
	}
	metadata := map[string]string{"target": device.DebugTarget, "deviceNode": "tcp:" + strconv.FormatInt(devicePort, 10), "hostNode": host, "direction": "reverse"}
	remote := "tcp:" + strconv.FormatInt(devicePort, 10)
	mappings, err := p.proxyInventory(ctx, device.DebugTarget)
	if err != nil {
		return nil, err
	}
	found, err := proxyroute.ReverseMatch(mappings, device.DebugTarget, remote, host)
	if err != nil || found || proxyroute.HDCUnambiguous(mappings, device.DebugTarget, remote, host) != nil {
		return nil, devicehostroute.Reject("HARMONY_PROXY_REVERSE_ALREADY_PRESENT")
	}
	return metadata, nil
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

// A complete host-wide inventory can establish an exact mapping's absence
// even when its original daemon is gone. It cannot authorize any mutation.
func (p *Provider) proxyGlobalInventory(ctx context.Context) ([]proxyroute.Mapping, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"fport", "ls"}, Timeout: 5 * time.Second, RequireEmptyStderr: true})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' && strings.TrimSpace(string(raw)) != "[Empty]" {
		return nil, errors.New("HARMONY_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.HDCInventory(raw)
}

func proxyRouteEndpoints(route devicehostroute.Binding) (string, string, error) {
	host, err := proxyroute.TCPPort(route.HostAddress)
	device, deviceErr := proxyroute.TCPPort(route.DeviceAddress)
	if err != nil || deviceErr != nil || route.Platform != "harmony" || route.Kind != "reverse" || route.DebugTarget == "" || route.Metadata["hostNode"] != host || route.Metadata["deviceNode"] != device || route.Metadata["direction"] != "reverse" || route.Metadata["target"] != route.DebugTarget {
		return "", "", errors.New("HARMONY_PROXY_REVERSE_OWNER_INVALID")
	}
	return device, host, nil
}

func (p *Provider) verifyProxyRoute(ctx context.Context, route devicehostroute.Binding) (string, string, error) {
	device, host, err := proxyRouteEndpoints(route)
	if err != nil {
		return "", "", err
	}
	target := devicehostroute.Device(route)
	if err := p.verifyDeviceIdentity(ctx, target); err != nil {
		return "", "", err
	}
	return device, host, nil
}

func (p *Provider) OpenHostRoute(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-declared", route), nil
	}
	device, host, err := p.verifyProxyRoute(ctx, route)
	if err != nil {
		return "", &devicehostroute.Error{Code: "HARMONY_PROXY_REVERSE_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	mappings, err := p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", &devicehostroute.Error{Code: "HARMONY_PROXY_REVERSE_INVENTORY_UNAVAILABLE", BeforeEffect: true, Cause: err}
	}
	found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host)
	if err != nil || found || proxyroute.HDCUnambiguous(mappings, route.DebugTarget, device, host) != nil {
		return "", devicehostroute.Reject("HARMONY_PROXY_REVERSE_ALREADY_PRESENT")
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
	return devicehostroute.Proof("hdc-reverse-ready", route), nil
}

func (p *Provider) CloseHostRoute(ctx context.Context, route devicehostroute.Binding) (proof string, resultErr error) {
	return p.closeHostRoute(ctx, route, nil)
}

func (p *Provider) closeHostRoute(ctx context.Context, route devicehostroute.Binding, beforeDispatch func() error) (proof string, resultErr error) {
	dispatched := false
	defer func() {
		if resultErr != nil && !dispatched {
			resultErr = &devicehostroute.Error{Code: "HARMONY_REVERSE_CLOSE_NOT_DISPATCHED", BeforeEffect: true, Cause: resultErr}
		}
	}()
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	device, host, err := proxyRouteEndpoints(route)
	if err != nil {
		return "", err
	}
	mappings, err := p.proxyGlobalInventory(ctx)
	if err != nil {
		return "", err
	}
	found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host)
	if err != nil {
		return "", err
	}
	if !found {
		return devicehostroute.Proof("hdc-reverse-absent-readonly", route), nil
	}
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", err
	}
	if err := proxyroute.HDCUnambiguous(mappings, route.DebugTarget, device, host); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if beforeDispatch != nil {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	dispatched = true
	_, removalErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", route.DebugTarget, "fport", "rm", device, host}, Timeout: 10 * time.Second})
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", errors.Join(removalErr, err)
	}
	mappings, err = p.proxyInventory(ctx, route.DebugTarget)
	if err != nil {
		return "", errors.Join(removalErr, err)
	}
	if remains, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil || remains {
		return "", errors.Join(removalErr, err, errors.New("HARMONY_PROXY_REVERSE_REMOVAL_UNCONFIRMED"))
	}
	if _, _, err := p.verifyProxyRoute(ctx, route); err != nil {
		return "", err
	}
	// A remove command may time out after applying the mutation. The exact
	// same-carrier inventory above is the authoritative outcome and supersedes
	// that command's missing receipt.
	return devicehostroute.Proof("hdc-reverse-absent", route), nil
}

func (p *Provider) ConfirmHostRouteAbsent(ctx context.Context, route devicehostroute.Binding) (string, error) {
	if route.Kind == "direct" {
		return devicehostroute.Proof("direct-route-descriptor-retired", route), nil
	}
	device, host, err := proxyRouteEndpoints(route)
	if err != nil {
		return "", err
	}
	mappings, err := p.proxyGlobalInventory(ctx)
	if err != nil {
		return "", err
	}
	if found, err := proxyroute.ReverseMatch(mappings, route.DebugTarget, device, host); err != nil {
		return "", err
	} else if found {
		return "", errors.New("HARMONY_PROXY_REVERSE_STILL_PRESENT")
	}
	return devicehostroute.Proof("hdc-reverse-absent-readonly", route), nil
}

func (p *Provider) VerifyHostRoute(ctx context.Context, route devicehostroute.Binding) error {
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
