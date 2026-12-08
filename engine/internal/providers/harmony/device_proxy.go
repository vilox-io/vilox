package harmony

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/proxyroute"
)

// HarmonyOS has no command that sets the WLAN proxy. A simulator reaches the
// host proxy through a fixed-port HDC reverse route; physical devices use the
// Mac LAN address directly. The user fills the proxy once in WLAN settings.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	if d.Kind != "simulator" {
		return nil
	}
	port, err := proxyPort(address)
	if err != nil {
		return err
	}
	route, err := p.reverseRoute(ctx, d, port)
	if err != nil {
		return err
	}
	if err := p.clearReverse(ctx, d, port); err != nil {
		return err
	}
	if err := p.dispatchReverse(ctx, d, route); err != nil {
		return err
	}
	p.setProxyPort(d.DeviceID, port)
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	if d.Kind != "simulator" {
		return nil
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return nil
	}
	if err := p.clearReverse(ctx, d, port); err != nil {
		return err
	}
	p.forgetProxyPort(d.DeviceID)
	return nil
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
	ip, ipErr := netip.ParseAddr(host)
	if ipErr != nil || !ip.IsLoopback() {
		return 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	return number, nil
}

func (p *Provider) clearReverse(ctx context.Context, d contracts.Device, port int) error {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	node := "tcp:" + strconv.Itoa(port)
	rows, err := p.proxyInventory(ctx, d.DebugTarget)
	if err != nil {
		return err
	}
	present, err := proxyroute.ReverseMatch(rows, d.DebugTarget, node, node)
	if err != nil || !present {
		return err
	}
	_, err = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "rm", node, node}, Timeout: 10 * time.Second})
	return err
}

func (p *Provider) reverseRoute(ctx context.Context, d contracts.Device, port int) (harmonyReverseRoute, error) {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return harmonyReverseRoute{}, errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	node := "tcp:" + strconv.Itoa(port)
	return harmonyReverseRoute{deviceNode: node, hostNode: node}, nil
}

func (p *Provider) dispatchReverse(ctx context.Context, d contracts.Device, route harmonyReverseRoute) error {
	_, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "rport", route.deviceNode, route.hostNode}, Timeout: 10 * time.Second})
	return err
}

func (p *Provider) setProxyPort(deviceID string, port int) {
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
