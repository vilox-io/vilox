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
		if d.Kind != "simulator" {
			return nil
		}
		current := p.proxyPort(d.DeviceID)
		if current == 0 {
			return nil
		}
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		err := p.clearReverse(clearCtx, d, current)
		p.forgetProxyPort(d.DeviceID)
		return err
	}

	current, err := p.readProxyValue(ctx, d)
	if err != nil {
		return errors.Join(err, rollbackReverse())
	}
	previous, hadPrevious := p.loadProxyState(identity)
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

	// Any failure before the new state is durable must put the device back in
	// the state the user had before this call.
	fail := func(cause error) error {
		restoreErr := p.writeProxyValue(ctx, d, original)
		var stateErr error
		if hadPrevious {
			stateErr = p.saveProxyState(identity, previous)
		} else {
			stateErr = p.deleteProxyState(identity)
		}
		return errors.Join(cause, restoreErr, stateErr, rollbackReverse())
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
	if err := p.saveProxyState(identity, deviceProxyState{Original: original, Written: proxy}); err != nil {
		return fail(err)
	}
	if err := p.verifyProxyReachable(ctx, d, proxy); err != nil {
		return fail(err)
	}
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	identity, identityErr := p.proxyIdentity(d)
	current, readErr := p.readProxyValue(ctx, d)
	state, hadState := p.loadProxyState(identity)
	allocated := p.allocatedPorts()
	var proxyErr error
	stateConsumed := false
	switch {
	case identityErr != nil:
		proxyErr = identityErr
	case readErr != nil:
		// Without a readable setting the only safe value left is the recorded
		// original. The write below reports the transport failure as well.
		if hadState {
			proxyErr = p.writeProxyValue(ctx, d, state.Original)
			stateConsumed = proxyErr == nil
		} else {
			proxyErr = readErr
		}
	case hadState:
		// A value the user changed during the session is newer than our saved
		// original; leave it alone. Our own value (including an empty setting
		// another actor cleared) restores the saved original.
		if current == "" || current == state.Written || p.isViloxProxy(current, state, true, allocated) {
			proxyErr = p.restoreProxyValue(ctx, d, state.Original)
			stateConsumed = proxyErr == nil
		} else {
			stateConsumed = true
		}
	default:
		// An orphan with no saved original can only be cleared when it is
		// recognisably a Vilox proxy.
		if p.isViloxProxy(current, deviceProxyState{}, false, allocated) {
			proxyErr = p.restoreProxyValue(ctx, d, "")
		}
	}
	var stateErr error
	// Keep the record when restoring the original failed: the next start can
	// still recognise the capture value and retry the restore.
	if identityErr == nil && hadState && stateConsumed {
		stateErr = p.deleteProxyState(identity)
	}
	if d.Kind != "simulator" {
		return errors.Join(proxyErr, stateErr)
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return errors.Join(proxyErr, stateErr)
	}
	reverseErr := p.clearReverse(ctx, d, port)
	p.forgetProxyPort(d.DeviceID)
	return errors.Join(proxyErr, stateErr, reverseErr)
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
