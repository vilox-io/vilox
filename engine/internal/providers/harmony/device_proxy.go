package harmony

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

// HarmonyOS has no command that sets the WLAN proxy. A simulator reaches the
// host proxy through a fixed-port HDC reverse route; physical devices use the
// Mac LAN address directly. The user fills the proxy once in WLAN settings.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	port, err := proxyPort(address)
	if err != nil {
		return err
	}
	if d.Kind != "simulator" {
		return nil
	}
	route, err := p.reverseRoute(ctx, d, port)
	if err != nil {
		return err
	}
	present, err := p.reversePresent(ctx, d, route)
	if err != nil {
		return err
	}
	if present {
		p.rememberProxyPort(d.DeviceID, port)
		return nil
	}
	if err := p.dispatchReverse(ctx, d, route); err != nil {
		return err
	}
	p.rememberProxyPort(d.DeviceID, port)
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	if d.DebugTarget == "" {
		return errors.New("HARMONY_DEBUG_TARGET_REQUIRED")
	}
	if d.Kind != "simulator" {
		return nil
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return nil
	}
	node := "tcp:" + strconv.Itoa(port)
	_, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "rport", "rm", node, node}, Timeout: 10 * time.Second})
	if err == nil {
		p.forgetProxyPort(d.DeviceID)
	}
	return err
}

type harmonyReverseRoute struct {
	deviceNode string
	hostNode   string
}

func proxyPort(address string) (int, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	return number, nil
}

func (p *Provider) reverseRoute(ctx context.Context, d contracts.Device, port int) (harmonyReverseRoute, error) {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return harmonyReverseRoute{}, errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	node := "tcp:" + strconv.Itoa(port)
	return harmonyReverseRoute{deviceNode: node, hostNode: node}, nil
}

func (p *Provider) reversePresent(ctx context.Context, d contracts.Device, route harmonyReverseRoute) (bool, error) {
	mappings, err := p.proxyInventory(ctx, d.DebugTarget)
	if err != nil {
		return false, err
	}
	return proxyroute.ReverseMatch(mappings, d.DebugTarget, route.deviceNode, route.hostNode)
}

func (p *Provider) dispatchReverse(ctx context.Context, d contracts.Device, route harmonyReverseRoute) error {
	_, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "rport", route.deviceNode, route.hostNode}, Timeout: 10 * time.Second})
	return err
}

func (p *Provider) rememberProxyPort(deviceID string, port int) {
	p.proxyMu.Lock()
	p.proxyPorts[deviceID] = port
	p.proxyMu.Unlock()
}

func (p *Provider) proxyPort(deviceID string) int {
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	return p.proxyPorts[deviceID]
}

func (p *Provider) forgetProxyPort(deviceID string) {
	p.proxyMu.Lock()
	delete(p.proxyPorts, deviceID)
	p.proxyMu.Unlock()
}
