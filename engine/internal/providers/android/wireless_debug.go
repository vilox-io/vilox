package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var wirelessPairCode = regexp.MustCompile(`^[0-9]{6}$`)

// These are the three service types in the official adb Wi-Fi architecture.
// An mDNS instance is an advertisement, never a trusted hardware identifier.
func parseWirelessServices(raw []byte) ([]contracts.WirelessCandidate, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || lines[0] != "List of discovered mdns services" {
		return nil, errors.New("ANDROID_WIRELESS_DISCOVERY_INVALID")
	}
	services := []contracts.WirelessCandidate{}
	seen := map[string]bool{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 || len(fields[0]) > 256 || !providers.WirelessNetworkAddress(fields[2]) || len(services) == 1024 {
			return nil, errors.New("ANDROID_WIRELESS_DISCOVERY_INVALID")
		}
		kind := map[string]string{"_adb-tls-pairing._tcp": "pairing_service", "_adb-tls-connect._tcp": "connect_service", "_adb._tcp": "legacy_service"}[strings.TrimSuffix(fields[1], ".")]
		key := fields[0] + "\x00" + fields[1] + "\x00" + fields[2]
		if kind == "" || seen[key] {
			return nil, errors.New("ANDROID_WIRELESS_DISCOVERY_INVALID")
		}
		seen[key] = true
		services = append(services, contracts.WirelessCandidate{Name: fields[0], Kind: kind, Target: fields[2], Transport: "network"})
	}
	sortWirelessCandidates(services)
	return services, nil
}

func sortWirelessCandidates(services []contracts.WirelessCandidate) {
	sort.Slice(services, func(i, j int) bool {
		if services[i].Kind != services[j].Kind {
			return services[i].Kind < services[j].Kind
		}
		if services[i].Name != services[j].Name {
			return services[i].Name < services[j].Name
		}
		return services[i].Target < services[j].Target
	})
}

func (p *Provider) DiscoverWireless(ctx context.Context) (contracts.WirelessDiscovery, error) {
	services, err := p.discoverWirelessServices(ctx)
	if err != nil {
		return contracts.WirelessDiscovery{}, &providers.CodedCause{Code: "ANDROID_WIRELESS_DISCOVERY_UNAVAILABLE", Cause: err}
	}
	return contracts.WirelessDiscovery{Platform: "android", Candidates: services, CheckedAt: store.Now()}, nil
}

func (p *Provider) PairWireless(ctx context.Context, address, code string) (contracts.WirelessPairResult, error) {
	if !providers.WirelessNetworkAddress(address) || !wirelessPairCode.MatchString(code) {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_FIELDS_REQUIRED"}
	}
	if err := ctx.Err(); err != nil {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_NOT_DISPATCHED", Cause: err}
	}
	// Keep the code out of process arguments. adb owns platform trust and may
	// auto-connect after pairing; this result claims only the confirmed pairing.
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"pair", address}, Stdin: []byte(code + "\n"), Timeout: 20 * time.Second})
	if err != nil {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_UNCONFIRMED", Dispatched: true, Cause: err}
	}
	// adb's interactive prompt and final response share stdout when stdin is a
	// pipe. Require the exact addressed success response, including its peer ID.
	text := strings.TrimSpace(string(raw))
	text = strings.TrimPrefix(text, "Enter pairing code: ")
	prefix := "Successfully paired to " + address + " [guid="
	identity, ok := strings.CutPrefix(text, prefix)
	if !ok || !strings.HasSuffix(identity, "]") {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_UNCONFIRMED", Dispatched: true}
	}
	identity = strings.TrimSuffix(identity, "]")
	if identity == "" || len(identity) > 256 || strings.ContainsAny(identity, " \t\r\n[]\x00") {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_UNCONFIRMED", Dispatched: true}
	}
	return contracts.WirelessPairResult{Platform: "android", Stage: "paired", Target: address, PairingIdentity: identity, CheckedAt: store.Now()}, nil
}

func (p *Provider) ConnectWirelessDebug(ctx context.Context, address string) (providers.WirelessDebugConnection, error) {
	if !providers.WirelessNetworkAddress(address) {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED"}
	}
	if err := ctx.Err(); err != nil {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_CONNECT_NOT_DISPATCHED", Cause: err}
	}
	failure := func(code string, err error) (providers.WirelessDebugConnection, error) {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: code, Dispatched: true, Cause: err}
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"connect", address}, Timeout: 20 * time.Second})
	if err != nil {
		return failure("ANDROID_WIRELESS_CONNECT_COMMAND_UNCONFIRMED", err)
	}
	if text := strings.TrimSpace(string(raw)); text != "connected to "+address && text != "already connected to "+address {
		return failure("ANDROID_WIRELESS_CONNECT_COMMAND_UNCONFIRMED", nil)
	}
	inventory, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return failure("ANDROID_WIRELESS_TRANSPORT_UNCONFIRMED", err)
	}
	id, err := lifecycleTransportID(string(inventory), address)
	if err != nil {
		return failure("ANDROID_WIRELESS_TRANSPORT_UNCONFIRMED", err)
	}
	identity, kind, err := p.runtimeIdentity(ctx, "-t", id)
	if err != nil {
		return failure("ANDROID_WIRELESS_HARDWARE_IDENTITY_UNCONFIRMED", err)
	}
	if kind != "physical" {
		return failure("ANDROID_WIRELESS_PHYSICAL_TARGET_REQUIRED", nil)
	}
	// Existing discovery is the only inventory producer. It already binds
	// USB/Wi-Fi aliases to the same physical serial or actual AVD identity.
	report, err := p.Discover(ctx)
	if err != nil {
		return failure("ANDROID_WIRELESS_INVENTORY_PUBLISH_UNCONFIRMED", err)
	}
	matched := false
	for _, device := range report.Devices {
		if device.DebugTarget == address && device.PlatformIdentityRef == identity {
			matched = true
		}
	}
	transport := &lifecycleTransport{provider: p, id: id, target: address, identity: identity}
	if err = transport.verify(ctx); err != nil || !matched {
		return failure("ANDROID_WIRELESS_BINDING_UNCONFIRMED", err)
	}
	return providers.WirelessDebugConnection{Discovery: report, Identity: identity}, nil
}
