package netplane

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

var errIOSPrimaryDNSAddressesAbsent = errors.New("IOS_PACKET_DNS_SERVICE_UNAVAILABLE")

// This is a snapshot of the primary service's ordinary unicast DNS policy.
// Scoped/supplemental unicast or encrypted resolvers cannot be represented by
// the literal DNS exchange service and therefore fail before listener creation.
func readIOSPacketDNSPolicy(ctx context.Context) (contracts.IOSPacketTunnelDNSPolicy, error) {
	var policy contracts.IOSPacketTunnelDNSPolicy
	if runtime.GOOS != "darwin" {
		return policy, errors.New("IOS_PACKET_DNS_MACOS_REQUIRED")
	}
	read := func(input string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "/usr/sbin/scutil", args...)
		cmd.Stdin = strings.NewReader(input)
		raw, err := cmd.Output()
		return string(raw), err
	}
	global, err := read("show State:/Network/Global/IPv4\nshow State:/Network/Global/IPv6\nquit\n")
	if err != nil {
		return policy, fmt.Errorf("IOS_PACKET_DNS_PRIMARY_UNAVAILABLE: %w", err)
	}
	services := map[string]bool{}
	interfaces := map[string]bool{}
	for _, line := range strings.Split(global, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if key == "PrimaryService" {
			services[value] = true
		}
		if key == "PrimaryInterface" {
			interfaces[value] = true
		}
	}
	if len(services) != 1 || len(interfaces) != 1 {
		return policy, errors.New("IOS_PACKET_DNS_PRIMARY_AMBIGUOUS")
	}
	service, iface := "", ""
	for value := range services {
		service = value
	}
	for value := range interfaces {
		iface = value
	}
	if service == "" || strings.Trim(service, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") != "" {
		return policy, errors.New("IOS_PACKET_DNS_PRIMARY_INVALID")
	}
	dynamic, err := read("show State:/Network/Service/" + service + "/DNS\nquit\n")
	if err != nil {
		return policy, fmt.Errorf("IOS_PACKET_DNS_SERVICE_UNAVAILABLE: %w", err)
	}
	configured, err := read("show Setup:/Network/Service/" + service + "/DNS\nquit\n")
	if err != nil {
		return policy, fmt.Errorf("IOS_PACKET_DNS_SERVICE_UNAVAILABLE: %w", err)
	}
	// A primary service's manual DNS takes precedence over DHCP. Verify the
	// selected record against the effective default even when it was configured
	// manually; an unrelated scoped or encrypted resolver is not equivalent.
	servers, err := iosPrimaryDNSServers(configured)
	if errors.Is(err, errIOSPrimaryDNSAddressesAbsent) {
		servers, err = iosPrimaryDNSServers(dynamic)
	}
	if err != nil {
		return policy, err
	}
	effective, err := read("", "--dns")
	if err != nil {
		return policy, fmt.Errorf("IOS_PACKET_DNS_EFFECTIVE_UNAVAILABLE: %w", err)
	}
	if err = verifyIOSPrimaryDNS(effective, servers, iface); err != nil {
		return policy, err
	}
	address, err := netip.ParseAddr(servers[0])
	if err != nil || address.Zone() != "" || address.IsUnspecified() || address.IsMulticast() {
		return policy, errors.New("IOS_PACKET_DNS_LITERAL_RESOLVER_REQUIRED")
	}
	policy = contracts.IOSPacketTunnelDNSPolicy{Source: "macos-primary-service-unicast", PrimaryServiceID: service, NetworkIdentity: captureHash([]any{global, configured, dynamic}), ResolverAddress: netip.AddrPortFrom(address, 53).String()}
	policy.Hash = captureHash(map[string]any{"source": policy.Source, "primaryServiceId": policy.PrimaryServiceID, "networkIdentity": policy.NetworkIdentity, "resolverAddress": policy.ResolverAddress})
	return policy, nil
}

func iosPrimaryDNSServers(raw string) ([]string, error) {
	if strings.Contains(raw, "SupplementalMatchDomains") || strings.Contains(raw, "SupplementalMatchOrders") || strings.Contains(raw, "ServerURL") || strings.Contains(raw, "ServerName") {
		return nil, errors.New("IOS_PACKET_DNS_POLICY_UNSUPPORTED")
	}
	var servers []string
	inside := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, ":")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if ok && key == "ServerAddresses" && strings.HasPrefix(value, "<array>") {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		if line == "}" {
			inside = false
			continue
		}
		if !ok {
			return nil, errors.New("IOS_PACKET_DNS_SERVICE_INVALID")
		}
		index, err := strconv.Atoi(key)
		if err != nil || index != len(servers) {
			return nil, errors.New("IOS_PACKET_DNS_SERVICE_INVALID")
		}
		if _, err = netip.ParseAddr(value); err != nil {
			return nil, errors.New("IOS_PACKET_DNS_LITERAL_RESOLVER_REQUIRED")
		}
		servers = append(servers, value)
	}
	if len(servers) == 0 {
		return nil, errIOSPrimaryDNSAddressesAbsent
	}
	return servers, nil
}

func verifyIOSPrimaryDNS(raw string, servers []string, iface string) error {
	// Ignore the explicitly scoped section: it repeats interface resolvers.
	// Every unscoped unicast resolver must be the selected primary default.
	if before, _, ok := strings.Cut(raw, "DNS configuration (for scoped queries)"); ok {
		raw = before
	}
	var blocks []string
	for _, block := range strings.Split(raw, "resolver #")[1:] {
		blocks = append(blocks, block)
	}
	defaultSeen := false
	for _, block := range blocks {
		mdns := false
		domain := ""
		var actual []string
		interfaceName := ""
		scanner := bufio.NewScanner(strings.NewReader(block))
		for scanner.Scan() {
			key, value, ok := strings.Cut(scanner.Text(), ":")
			if !ok {
				continue
			}
			key, value = strings.TrimSpace(key), strings.TrimSpace(value)
			switch {
			case key == "options":
				if value == "mdns" {
					mdns = true
				} else if value != "" {
					return errors.New("IOS_PACKET_DNS_POLICY_UNSUPPORTED")
				}
			case key == "domain":
				domain = value
			case strings.HasPrefix(key, "nameserver["):
				actual = append(actual, value)
			case key == "if_index":
				if start := strings.Index(value, "("); start >= 0 && strings.HasSuffix(value, ")") {
					interfaceName = value[start+1 : len(value)-1]
				}
			case key == "port":
				if value != "53" {
					return errors.New("IOS_PACKET_DNS_POLICY_UNSUPPORTED")
				}
			}
		}
		if scanner.Err() != nil {
			return scanner.Err()
		}
		if mdns {
			continue
		}
		if domain != "" || defaultSeen || len(actual) != len(servers) || interfaceName != "" && interfaceName != iface {
			return errors.New("IOS_PACKET_DNS_POLICY_UNSUPPORTED")
		}
		for index, value := range actual {
			if value != servers[index] {
				return errors.New("IOS_PACKET_DNS_EFFECTIVE_CHANGED")
			}
		}
		defaultSeen = true
	}
	if !defaultSeen {
		return errors.New("IOS_PACKET_DNS_EFFECTIVE_UNAVAILABLE")
	}
	return nil
}
