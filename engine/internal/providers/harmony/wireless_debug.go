package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"sort"
	"time"
)

func (p *Provider) DiscoverWireless(ctx context.Context) (contracts.WirelessDiscovery, error) {
	report, _, err := p.hdcInventory(ctx)
	if err != nil {
		return contracts.WirelessDiscovery{}, &providers.CodedCause{Code: "HARMONY_WIRELESS_DISCOVERY_UNCONFIRMED", Cause: err}
	}
	candidates := []contracts.WirelessCandidate{}
	for _, device := range report.Devices {
		if len(candidates) == 1024 {
			return contracts.WirelessDiscovery{}, errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
		}
		transport := "unknown"
		for _, carrier := range device.Presence.Carriers {
			if carrier.DebugTarget == device.DebugTarget {
				transport = carrier.Kind
			}
		}
		if transport == "network" {
			host, _, err := net.SplitHostPort(device.DebugTarget)
			if err == nil && net.ParseIP(host).IsLoopback() {
				transport = "local"
			}
		}
		candidates = append(candidates, contracts.WirelessCandidate{Kind: "device", Name: device.Model, Target: device.DebugTarget,
			Transport: transport, ConnectionState: "connected"})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Target < candidates[j].Target })
	// HDC lists current targets, not an mDNS pairing service. An endpoint not
	// listed here can still be supplied explicitly after enabling TCP on-device.
	return contracts.WirelessDiscovery{Platform: "harmony", Candidates: candidates, CheckedAt: store.Now()}, nil
}

func (p *Provider) ConnectWirelessDebug(ctx context.Context, target string) (providers.WirelessDebugConnection, error) {
	if !providers.WirelessNetworkAddress(target) {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "EXPLICIT_REMOTE_NETWORK_ENDPOINT_REQUIRED"}
	}
	if err := ctx.Err(); err != nil {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "HARMONY_WIRELESS_CONNECT_NOT_DISPATCHED", Cause: err}
	}
	failure := func(err error) (providers.WirelessDebugConnection, error) {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "HARMONY_WIRELESS_CONNECTION_UNCONFIRMED", Dispatched: true, Cause: err}
	}
	// tmode can restart/disconnect the source. Only connect to an explicitly
	// enabled remote TCP endpoint; no mode changes, removal or fallback occur.
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"tconn", target}, Timeout: 30 * time.Second}); err != nil {
		return failure(err)
	}
	inventory, _, err := p.hdcInventory(ctx)
	if err != nil {
		return failure(err)
	}
	var selected *contracts.Device
	for _, device := range inventory.Devices {
		if device.DebugTarget != target {
			continue
		}
		network := false
		for _, carrier := range device.Presence.Carriers {
			network = network || carrier.DebugTarget == target && carrier.Kind == "network" && carrier.State == "available"
		}
		if !network {
			return failure(errors.New("HARMONY_REMOTE_TCP_CARRIER_REQUIRED"))
		}
		value := device
		selected = &value
	}
	if selected == nil {
		return failure(errors.New("HARMONY_CONNECTED_TARGET_NOT_OBSERVED"))
	}
	udid, err := p.hardwareIdentity(ctx, *selected)
	if err != nil {
		return failure(err)
	}
	identity := "harmony:" + udid
	report, err := p.Discover(ctx)
	if err != nil {
		return failure(err)
	}
	for _, device := range report.Devices {
		if device.DebugTarget != target || device.PlatformIdentityRef != identity || device.Kind == "simulator" {
			continue
		}
		if err := p.verifyDeviceIdentity(ctx, device); err != nil {
			return failure(err)
		}
		return providers.WirelessDebugConnection{Discovery: report, Identity: identity}, nil
	}
	return failure(errors.New("HARMONY_WIRELESS_HARDWARE_UNCONFIRMED"))
}
