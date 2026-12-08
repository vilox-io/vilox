package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var wirelessPairCode = regexp.MustCompile(`^[0-9]{6}$`)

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

func (p *Provider) DiscoverWireless(ctx context.Context) (providers.WirelessDiscovery, error) {
	services, err := p.discoverWirelessServices(ctx)
	if err != nil {
		return providers.WirelessDiscovery{}, &providers.CodedCause{Code: "ANDROID_WIRELESS_DISCOVERY_UNAVAILABLE", Cause: err}
	}
	return providers.WirelessDiscovery{Platform: "android", Candidates: services, CheckedAt: store.Now()}, nil
}

func (p *Provider) PairWireless(ctx context.Context, address, code string) (providers.WirelessPairResult, error) {
	if !providers.WirelessNetworkAddress(address) || !wirelessPairCode.MatchString(code) {
		return providers.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_FIELDS_REQUIRED"}
	}
	if err := ctx.Err(); err != nil {
		return providers.WirelessPairResult{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_PAIRING_NOT_DISPATCHED", Cause: err}
	}
	// Keep the code out of process arguments. adb owns platform trust and may
	// auto-connect after pairing; this result claims only the confirmed pairing.
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"pair", address}, Stdin: []byte(code + "\n"), Timeout: 20 * time.Second})
	if err != nil {
		return providers.WirelessPairResult{}, err
	}
	// adb's interactive prompt and final response share stdout when stdin is a
	// pipe. Require the exact addressed success response, including its peer ID.
	text := strings.TrimSpace(string(raw))
	text = strings.TrimPrefix(text, "Enter pairing code: ")
	prefix := "Successfully paired to " + address + " [guid="
	identity, ok := strings.CutPrefix(text, prefix)
	if !ok || !strings.HasSuffix(identity, "]") {
		return providers.WirelessPairResult{}, errors.New("adb pair returned an unexpected response")
	}
	identity = strings.TrimSuffix(identity, "]")
	if identity == "" || len(identity) > 256 || strings.ContainsAny(identity, " \t\r\n[]\x00") {
		return providers.WirelessPairResult{}, errors.New("adb pair returned an invalid identity")
	}
	return providers.WirelessPairResult{Platform: "android", Stage: "paired", Target: address, PairingIdentity: identity, CheckedAt: store.Now()}, nil
}

func (p *Provider) ConnectWirelessDebug(ctx context.Context, address string) (providers.WirelessDebugConnection, error) {
	if !providers.WirelessNetworkAddress(address) {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED"}
	}
	if err := ctx.Err(); err != nil {
		return providers.WirelessDebugConnection{}, &providers.WirelessDebugError{Code: "ANDROID_WIRELESS_CONNECT_NOT_DISPATCHED", Cause: err}
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"connect", address}, Timeout: 20 * time.Second})
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	if text := strings.TrimSpace(string(raw)); text != "connected to "+address && text != "already connected to "+address {
		return providers.WirelessDebugConnection{}, errors.New("adb connect returned an unexpected response")
	}
	inventory, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	id, err := lifecycleTransportID(string(inventory), address)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	identity, kind, err := p.runtimeIdentity(ctx, "-t", id)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	if kind != "physical" {
		return providers.WirelessDebugConnection{}, errors.New("ANDROID_WIRELESS_PHYSICAL_TARGET_REQUIRED")
	}
	// Existing discovery is the only inventory producer. It already binds
	// USB/Wi-Fi aliases to the same physical serial or actual AVD identity.
	report, err := p.Discover(ctx)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	return providers.WirelessDebugConnection{Discovery: report, Identity: identity}, nil
}
