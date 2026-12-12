package android

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
//
// SetDeviceProxy owns three pieces of durable state: the ADB reverse route, the
// device's previous proxy value, and the value Vilox writes. The previous value
// is restored by ClearDeviceProxy; if the Engine dies before teardown, the next
// SetDeviceProxy recognises its own recorded value and reuses that original.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	proxy := address
	_, port, err := androidProxyAddress(address)
	if err != nil {
		return err
	}
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return err
	}
	if d.Kind == "simulator" {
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
	rollbackReverse := func() error {
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return p.clearProxyReverse(clearCtx, d)
	}

	current, err := p.readProxyValue(ctx, d)
	if err != nil {
		return errors.Join(err, rollbackReverse())
	}
	previous, hadPrevious, stateReadErr := p.loadProxyState(identity)
	if stateReadErr != nil {
		return errors.Join(stateReadErr, rollbackReverse())
	}
	allocated := p.allocatedPorts()
	owned := p.isViloxProxy(current, previous, hadPrevious, allocated)
	original := current
	if owned {
		if hadPrevious && current == previous.Written {
			original = previous.Original
			slog.WarnContext(ctx, "android proxy was left by an earlier capture session; restoring its saved original", "deviceId", d.DeviceID, "proxy", current)
		} else {
			// The value points at a Vilox-owned port but no matching record
			// survives. It cannot be someone's real proxy, so clear it rather
			// than preserve a dead endpoint as the original.
			original = ""
			slog.WarnContext(ctx, "android proxy points at Vilox without saved state; treating it as a dead capture proxy", "deviceId", d.DeviceID, "proxy", current)
		}
		if _, stalePort, ok := splitProxySetting(current); ok && stalePort != port && !portListening(stalePort) {
			slog.WarnContext(ctx, "android stale Vilox proxy port is not listening", "deviceId", d.DeviceID, "port", stalePort)
		}
	}

	// ADB can disconnect after applying the write but before returning its
	// result. Save the original first so an explicit stop can still restore it.
	fail := func(cause error) error {
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		clearErr := p.ClearDeviceProxy(clearCtx, d)
		return errors.Join(cause, clearErr)
	}
	if err := p.saveProxyState(identity, deviceProxyState{Original: original, Written: proxy}); err != nil {
		return errors.Join(err, rollbackReverse())
	}
	if current != proxy {
		if err := p.writeProxyValue(ctx, d, proxy); err != nil {
			return fail(err)
		}
	}
	applied, err := p.readProxyValue(ctx, d)
	if err != nil {
		return fail(err)
	}
	if applied != proxy {
		return fail(errors.New("ANDROID_PROXY_NOT_APPLIED"))
	}
	if err := p.verifyProxyReachable(ctx, d, proxy); err != nil {
		return fail(err)
	}
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	return errors.Join(p.clearProxySetting(ctx, d), p.clearProxyReverse(ctx, d))
}

func (p *Provider) clearProxySetting(ctx context.Context, d contracts.Device) error {
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return err
	}
	state, saved, err := p.loadProxyState(identity)
	if err != nil {
		return err
	}
	// The setting may already be restored while reverse removal is pending.
	if !saved && d.Kind == "simulator" && p.proxyPort(d.DeviceID) != 0 {
		return nil
	}
	current, err := p.readProxyValue(ctx, d)
	if err != nil {
		return err
	}
	if !saved {
		if p.isViloxProxy(current, state, false, p.allocatedPorts()) {
			return p.restoreProxyValue(ctx, d, "")
		}
		return nil
	}
	// A different value, including an explicitly cleared proxy, belongs to
	// the user. Keep the snapshot on transport or restore failures.
	if current == state.Written {
		if err := p.restoreProxyValue(ctx, d, state.Original); err != nil {
			return err
		}
	}
	return p.deleteProxyState(identity)
}

func (p *Provider) clearProxyReverse(ctx context.Context, d contracts.Device) error {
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

func (p *Provider) DeviceProxyPending(d contracts.Device, address string) (bool, error) {
	if d.Platform != "android" {
		return false, nil
	}
	_, port, err := androidProxyAddress(address)
	if err != nil {
		return false, err
	}
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return false, err
	}
	state, hadState, err := p.loadProxyState(identity)
	if err != nil {
		return false, err
	}
	if hadState && state.Written == address {
		return true, nil
	}
	return d.Kind == "simulator" && p.proxyPort(d.DeviceID) == port, nil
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

func (p *Provider) readProxyValue(ctx context.Context, d contracts.Device) (string, error) {
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "get", "global", "http_proxy"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		return "", err
	}
	return normalizeProxySetting(string(raw)), nil
}

func (p *Provider) writeProxyValue(ctx context.Context, d contracts.Device, value string) error {
	_, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", proxySettingValue(value)},
		Timeout: 10 * time.Second,
	})
	return err
}

func (p *Provider) restoreProxyValue(ctx context.Context, d contracts.Device, value string) error {
	if err := p.writeProxyValue(ctx, d, value); err != nil {
		return err
	}
	applied, err := p.readProxyValue(ctx, d)
	if err != nil {
		return err
	}
	if applied != normalizeProxySetting(value) {
		return fmt.Errorf("ANDROID_PROXY_RESTORE_NOT_APPLIED: wanted %q", proxySettingValue(value))
	}
	return nil
}

// verifyProxyReachable proves that the device can reach the exact listener
// Vilox wrote into the system proxy. The probe asks the capture endpoint for
// its CA, so a captive portal or another proxy cannot satisfy it. It exercises
// the network path and listener, not the app-level proxy setting (already
// verified by reading settings back); that split keeps the probe to one shell
// command without changing the executor APK.
func (p *Provider) verifyProxyReachable(ctx context.Context, d contracts.Device, address string) error {
	host, port, err := androidProxyAddress(address)
	if err != nil {
		return err
	}
	// toybox nc exits as soon as its stdin closes, so piping printf straight
	// into nc makes it give up before the response arrives. Keeping stdin open
	// for a moment after the request lets nc read the reply.
	script := fmt.Sprintf(
		"if command -v nc >/dev/null 2>&1; then { printf 'HEAD http://vilox.ca/ HTTP/1.1\\r\\nHost: vilox.ca\\r\\nConnection: close\\r\\n\\r\\n'; sleep 2; } | { if command -v timeout >/dev/null 2>&1; then timeout 5 nc %s %d; else nc %s %d; fi; } 2>/dev/null; else echo VILOX_PROXY_PROBE_TOOL_MISSING; fi; exit 0",
		host, port, host, port,
	)
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", script},
		Timeout: 8 * time.Second,
	})
	if err != nil {
		return err
	}
	output := string(raw)
	if strings.Contains(output, "VILOX_PROXY_PROBE_TOOL_MISSING") {
		slog.WarnContext(ctx, "android proxy probe unavailable: device has no nc; capture path was not verified", "deviceId", d.DeviceID, "address", address)
		return nil
	}
	if strings.Contains(output, "application/x-x509-ca-cert") && strings.Contains(output, "HTTP/1.") {
		return nil
	}
	return fmt.Errorf("ANDROID_PROXY_UNREACHABLE: device could not reach Vilox capture at %s; confirm the device and Mac share a Wi-Fi network and the Mac LAN address has not changed", address)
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
