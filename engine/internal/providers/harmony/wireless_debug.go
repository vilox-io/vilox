package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) DiscoverWireless(ctx context.Context) (contracts.WirelessDiscovery, error) {
	// HDC advertises the count on stdout and adds the returned endpoints to
	// its daemon map as Ready. The following inventory is the endpoint source;
	// discovery does not connect, authorize, or establish hardware identity.
	out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"discover"}, RequireEmptyStderr: true})
	if err != nil {
		return contracts.WirelessDiscovery{}, &providers.CodedCause{Code: "HARMONY_WIRELESS_DISCOVERY_UNCONFIRMED", Cause: err}
	}
	if _, err = parseHDCDiscover(out); err != nil {
		return contracts.WirelessDiscovery{}, err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"list", "targets", "-v"}, Timeout: 3 * time.Second, RequireEmptyStderr: true})
	if err != nil {
		return contracts.WirelessDiscovery{}, &providers.CodedCause{Code: "HARMONY_WIRELESS_DISCOVERY_UNCONFIRMED", Cause: err}
	}
	if _, _, err = parseHDCTargets(raw); err != nil {
		return contracts.WirelessDiscovery{}, &providers.CodedCause{Code: "HARMONY_WIRELESS_DISCOVERY_INVALID", Cause: err}
	}
	candidates := []contracts.WirelessCandidate{}
	seen := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "[Empty]" {
			break
		}
		fields := strings.Fields(line) // Already validated by parseHDCTargets.
		target, state := fields[0], fields[2]
		transport := "unknown"
		switch fields[1] {
		case "USB":
			transport = "usb"
		case "TCP":
			var local bool
			target, local, err = hdcWirelessEndpoint(target)
			if err != nil {
				return contracts.WirelessDiscovery{}, err
			}
			transport = "network"
			if local {
				transport = "local"
			}
		}
		candidate := contracts.WirelessCandidate{Kind: "device", Name: "", Target: target, Transport: transport, ConnectionState: "unknown"}
		switch state {
		case "Connected":
			candidate.ConnectionState = "connected"
		case "Unauthorized":
			candidate.PairingState = "unpaired"
		case "Ready", "Offline", "Unknown":
			if transport != "network" {
				continue
			}
			candidate.Kind = "connect_service"
			if state == "Offline" {
				candidate.ConnectionState = "disconnected"
			}
		default:
			return contracts.WirelessDiscovery{}, errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
		}
		if index, exists := seen[target]; exists {
			if candidate.ConnectionState == "connected" {
				candidates[index] = candidate
			}
			continue
		}
		if len(candidates) == 1024 {
			return contracts.WirelessDiscovery{}, errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
		}
		seen[target] = len(candidates)
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Target < candidates[j].Target })
	return contracts.WirelessDiscovery{Platform: "harmony", Candidates: candidates, CheckedAt: store.Now()}, nil
}

var hdcDiscoverNotice = regexp.MustCompile(`^\[Info\]Please add HDC server's firewall ruler to allow udp incoming, udpport:([0-9]+)$`)
var hdcDiscoverTotal = regexp.MustCompile(`^\[Info\]Broadcast find daemon, total:([0-9]+)$`)

func parseHDCDiscover(raw []byte) (uint64, error) {
	invalid := errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n")), "\n")
	if len(lines) != 2 {
		return 0, invalid
	}
	notice, total := hdcDiscoverNotice.FindStringSubmatch(lines[0]), hdcDiscoverTotal.FindStringSubmatch(lines[1])
	if notice == nil || total == nil {
		return 0, invalid
	}
	port, err := strconv.ParseUint(notice[1], 10, 16)
	if err != nil || port == 0 {
		return 0, invalid
	}
	count, err := strconv.ParseUint(total[1], 10, 64)
	if err != nil || count > 1024 {
		return 0, invalid
	}
	return count, nil // Zero is a successful empty broadcast, not a command failure.
}

func hdcWirelessEndpoint(target string) (string, bool, error) {
	// RecvUDPEntry joins the numeric source address and advertised port with
	// a colon, including unbracketed IPv6. Normalize that address, not a guessed
	// destination; ConnectWirelessDebug still independently proves the carrier.
	host, port, err := net.SplitHostPort(target)
	if err != nil && !strings.HasPrefix(target, "[") {
		if split := strings.LastIndexByte(target, ':'); split >= 0 {
			host, port = target[:split], target[split+1:]
		}
	}
	ip, ipErr := netip.ParseAddr(host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if ipErr != nil || portErr != nil || number == 0 || strconv.FormatUint(number, 10) != port || ip.Zone() != "" {
		return "", false, errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return "", false, errors.New("HARMONY_WIRELESS_DISCOVERY_INVALID")
	}
	return net.JoinHostPort(ip.String(), port), ip.IsLoopback(), nil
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
	_, connectErr := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"tconn", target}, Timeout: 30 * time.Second})
	// Read the resulting authorization fact once, without dispatching another
	// connection when the device is still waiting for system trust.
	inventory, _, inventoryErr := p.hdcInventory(ctx)
	if inventoryErr == nil {
		for _, unavailable := range inventory.Failures {
			if unavailable.DebugTarget == target && unavailable.Code == "HARMONY_TARGET_UNAUTHORIZED" {
				return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "HARMONY_WIRELESS_AUTHORIZATION_REQUIRED", Dispatched: true,
					Cause: errors.Join(connectErr, errors.New(unavailable.Code))}
			}
		}
	}
	if err := errors.Join(connectErr, inventoryErr); err != nil {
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
