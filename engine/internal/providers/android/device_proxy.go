package android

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
)

// Android emulators present 127.0.0.1 as device loopback. Capture listens on
// the Mac, so a simulator needs an ADB reverse route from that same device port
// to the host capture listener before the global proxy can carry traffic.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	proxy := address
	if d.Kind == "simulator" {
		_, port, err := androidProxyAddress(address)
		if err != nil {
			return err
		}
		node := "tcp:" + strconv.Itoa(port)
		if err := p.clearReverse(ctx, d, port); err != nil {
			return err
		}
		if _, err := providers.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    []string{"-s", d.DebugTarget, "reverse", node, node},
			Timeout: 10 * time.Second,
		}); err != nil {
			return err
		}
		p.setProxyPort(d.DeviceID, port)
	}
	if _, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", proxy},
		Timeout: 10 * time.Second,
	}); err != nil {
		p.clearProxyAfterSetupFailure(d)
		return err
	}
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "get", "global", "http_proxy"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		p.clearProxyAfterSetupFailure(d)
		return err
	}
	if strings.TrimSpace(string(raw)) != proxy {
		p.clearProxyAfterSetupFailure(d)
		return errors.New("ANDROID_PROXY_NOT_APPLIED")
	}
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	_, proxyErr := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", ":0"},
		Timeout: 10 * time.Second,
	})
	if d.Kind != "simulator" {
		return proxyErr
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return proxyErr
	}
	reverseErr := p.clearReverse(ctx, d, port)
	p.forgetProxyPort(d.DeviceID)
	return errors.Join(proxyErr, reverseErr)
}

func androidProxyAddress(address string) (string, int, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host == "" || portText == "" {
		return "", 0, errors.New("ANDROID_PROXY_ADDRESS_INVALID")
	}
	if _, ipErr := netip.ParseAddr(host); ipErr != nil {
		return "", 0, errors.New("ANDROID_PROXY_ADDRESS_INVALID")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portText {
		return "", 0, errors.New("ANDROID_PROXY_ADDRESS_INVALID")
	}
	return host, port, nil
}

func (p *Provider) clearReverse(ctx context.Context, d contracts.Device, port int) error {
	if d.Platform != "android" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return errors.New("ANDROID_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	node := "tcp:" + strconv.Itoa(port)
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "reverse", "--list"},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		return err
	}
	present := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		// adb reverse --list prints "<serial> tcp:<device> tcp:<host>"; older
		// adb versions omit the serial column.
		switch {
		case len(fields) >= 3 && fields[len(fields)-2] == node && fields[len(fields)-1] == node:
			present = true
		case len(fields) == 2 && fields[0] == node && fields[1] == node:
			present = true
		}
	}
	if !present {
		return nil
	}
	_, err = providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "reverse", "--remove", node},
		Timeout: 10 * time.Second,
	})
	return err
}

func (p *Provider) clearProxyAfterSetupFailure(d contracts.Device) {
	if d.Kind != "simulator" {
		return
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return
	}
	clearCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 10*time.Second)
	_ = p.clearReverse(clearCtx, d, port)
	cancel()
	p.forgetProxyPort(d.DeviceID)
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
