package harmony

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/proxyroute"
)

// HarmonyOS has no command that sets the WLAN proxy, so the system WLAN
// settings are driven through the executor's UiTest capability. A simulator
// reaches the host proxy through a fixed-port HDC reverse route and fills
// 127.0.0.1:port in WLAN settings; physical devices share the host LAN and use
// the Mac LAN address directly. The route is established before the UI fill so
// the very first proxied request already resolves.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	host, port, err := proxyAddress(address)
	if err != nil {
		return err
	}
	if d.Kind != "simulator" {
		// No reverse route exists for a physical device; the WLAN proxy is the
		// Mac LAN address and the capture port directly.
		return p.applyWLANProxy(ctx, d, host, port)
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
	// The device end of the reverse route is the loopback port, not the host
	// LAN address: proxied traffic enters the route at 127.0.0.1:port and
	// emerges at the host capture listener.
	if err := p.applyWLANProxy(ctx, d, "127.0.0.1", port); err != nil {
		// The reverse route was established above; undo it before returning the
		// failure so capture.start does not leave a half-configured device.
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if clearErr := p.clearReverse(clearCtx, d, port); clearErr != nil {
			return errors.Join(err, clearErr)
		}
		return err
	}
	return nil
}

// proxyAddress parses the capture address the netplane computed for this
// device. Simulators receive the loopback reverse endpoint, physical devices
// the Mac LAN address; both must be a host:port with a valid numeric port.
func proxyAddress(address string) (string, int, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || host == "" || portText == "" {
		return "", 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	if _, ipErr := netip.ParseAddr(host); ipErr != nil {
		return "", 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portText {
		return "", 0, errors.New("HARMONY_PROXY_ADDRESS_INVALID")
	}
	return host, port, nil
}

func (p *Provider) pendingMemoryWLANProxy(deviceID string) (wlanProxyChange, bool) {
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	change, ok := p.wlanProxies[deviceID]
	return change, ok
}

func (p *Provider) pendingWLANProxy(d contracts.Device, network string) (wlanProxyChange, bool, error) {
	if d.Kind == "physical" {
		return p.pendingPhysicalWLANProxy(d.DeviceID, network)
	}
	change, pending := p.pendingMemoryWLANProxy(d.DeviceID)
	if pending && network != "" && change.network != network {
		return wlanProxyChange{}, false, nil
	}
	return change, pending, nil
}

func (p *Provider) rememberWLANProxy(d contracts.Device, change wlanProxyChange) error {
	if d.Kind == "physical" {
		return p.rememberPhysicalWLANProxy(d.DeviceID, change)
	}
	p.proxyMu.Lock()
	p.wlanProxies[d.DeviceID] = change
	p.proxyMu.Unlock()
	return nil
}

func (p *Provider) forgetWLANProxy(d contracts.Device, change wlanProxyChange) error {
	if d.Kind == "physical" {
		return p.forgetPhysicalWLANProxy(d.DeviceID, change.network, change.written)
	}
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	if p.wlanProxies[d.DeviceID] == change {
		delete(p.wlanProxies, d.DeviceID)
	}
	return nil
}

func (p *Provider) DeviceProxyPending(d contracts.Device, address string) (bool, error) {
	if d.Platform != "harmony" {
		return false, nil
	}
	host, port, err := proxyAddress(address)
	if err != nil {
		return false, err
	}
	if d.Kind == "simulator" && host == "127.0.0.1" && p.proxyPort(d.DeviceID) == port {
		return true, nil
	}
	if d.Kind == "physical" {
		return p.physicalWLANProxyWritten(d, host, strconv.Itoa(port))
	}
	change, pending, err := p.pendingWLANProxy(d, "")
	if err != nil {
		return false, err
	}
	expected := wlanProxyState{manual: true, host: host, port: strconv.Itoa(port)}
	return pending && change.written == expected, nil
}

func (p *Provider) clearPhysicalWLANProxy(ctx context.Context, d contracts.Device) error {
	records, _, err := p.physicalProxyRecords(d.DeviceID)
	if err != nil || len(records) == 0 {
		return err
	}
	defer p.leaveSettings(ctx, d)
	network, nodes, err := p.openConnectedNetworkDetail(ctx, d)
	if err != nil {
		return fmt.Errorf("HARMONY_PROXY_NETWORK_UNVERIFIED: %w", err)
	}
	record, found := records[network]
	if !found {
		return errWLANProxyRestoreNetworkChanged
	}
	change, err := record.change(network)
	if err != nil {
		return err
	}
	current, proxyPage, err := p.openWLANProxyState(ctx, d, nodes)
	if err != nil {
		return fmt.Errorf("HARMONY_PROXY_VALUE_UNVERIFIED: %w", err)
	}
	return p.restoreObservedWLANProxy(ctx, d, proxyPage, change, current)
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wlanProxyTimeout)
	defer cancel()
	var restoreErr error
	if d.Kind == "physical" {
		restoreErr = p.clearPhysicalWLANProxy(restoreCtx, d)
	} else if change, pending := p.pendingMemoryWLANProxy(d.DeviceID); pending {
		defer p.leaveSettings(restoreCtx, d)
		restoreErr = p.restoreWLANProxy(restoreCtx, d, change)
	}
	if errors.Is(restoreErr, errWLANProxyRestoreValueChanged) {
		restoreErr = nil
	}
	if d.Kind != "simulator" {
		return restoreErr
	}
	port := p.proxyPort(d.DeviceID)
	if port == 0 {
		return restoreErr
	}
	if err := p.clearReverse(context.WithoutCancel(ctx), d, port); err != nil {
		return errors.Join(restoreErr, err)
	}
	return restoreErr
}

type harmonyReverseRoute struct {
	deviceNode string
	hostNode   string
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
	if err != nil {
		return err
	}
	if present {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "rm", node, node}, Timeout: 10 * time.Second})
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte("[Fail]")) {
			return errors.New("HARMONY_PROXY_REVERSE_REMOVE_FAILED")
		}
	}
	p.forgetProxyPort(d.DeviceID, port)
	return nil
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

func (p *Provider) forgetProxyPort(deviceID string, port int) {
	p.proxyMu.Lock()
	if p.proxyPorts[deviceID] == port {
		delete(p.proxyPorts, deviceID)
	}
	p.proxyMu.Unlock()
}
