//go:build !darwin

package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"errors"
	"strings"
	"time"
)

func (p *Provider) discoverWirelessServices(ctx context.Context) ([]contracts.WirelessCandidate, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"mdns", "services"}, Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	return parseWirelessServices(raw)
}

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
