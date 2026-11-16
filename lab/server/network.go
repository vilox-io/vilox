package main

import (
	"context"
	"errors"
	"net"
	"net/url"
)

func lanAddress(name string) (string, error) {
	device, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	if device.Flags&net.FlagUp == 0 || device.Flags&net.FlagLoopback != 0 {
		return "", errors.New("LAB_LAN_INTERFACE_UNAVAILABLE")
	}
	addresses, err := device.Addrs()
	if err != nil {
		return "", err
	}
	var ipv4, ipv6 []string
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err != nil || !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip.To4() != nil {
			ipv4 = append(ipv4, ip.String())
		} else {
			ipv6 = append(ipv6, ip.String())
		}
	}
	// Use one address family consistently for the listener, certificate and
	// advertised route. Never choose between ambiguous interface addresses.
	selected := ipv4
	if len(selected) == 0 {
		selected = ipv6
	}
	if len(selected) != 1 {
		return "", errors.New("LAB_LAN_ADDRESS_UNAVAILABLE_OR_AMBIGUOUS")
	}
	return selected[0], nil
}

func automaticFixtureAddresses(ctx context.Context, name, httpPort, tlsPort string) (string, []string, []string, []string, error) {
	if name == "" {
		var err error
		name, err = primaryLANInterface(ctx)
		if err != nil {
			return "", nil, nil, nil, err
		}
	}
	ip, err := lanAddress(name)
	if err != nil {
		return "", nil, nil, nil, err
	}
	ips := []string{"127.0.0.1", ip}
	var plain, secure []string
	for _, host := range ips {
		plain = append(plain, net.JoinHostPort(host, httpPort))
		secure = append(secure, net.JoinHostPort(host, tlsPort))
	}
	return name, plain, secure, ips, nil
}

func (l *Lab) fixtureNetwork(ctx context.Context) map[string]any {
	value := map[string]any{"state": "ready", "lanOrigins": []string{}, "unavailableOrigins": []string{}}
	if l.tlsFixture == nil {
		value["state"] = "unavailable"
		return value
	}
	lan, unavailable := []string{}, []string{}
	for _, origin := range l.tlsFixture.HTTPOrigins {
		parsed, err := url.Parse(origin)
		if err != nil {
			value["state"] = "unavailable"
			return value
		}
		ip := net.ParseIP(parsed.Hostname())
		if ip != nil && !ip.IsLoopback() {
			lan = append(lan, origin)
			if _, err := listenerInterface(ip); err != nil {
				unavailable = append(unavailable, origin)
			}
		}
	}
	value["lanOrigins"], value["unavailableOrigins"] = lan, unavailable
	if len(unavailable) != 0 {
		value["state"] = "changed"
	}
	if l.lanInterface != "" {
		value["interface"] = l.lanInterface
	}
	if l.followPrimary {
		// Automatic selection follows the current primary service. A new task
		// must not silently keep using a former LAN that still has an address.
		current, err := primaryLANInterface(ctx)
		if err != nil {
			value["state"] = "unavailable"
		} else if current != l.lanInterface {
			value["state"] = "changed"
		}
	}
	return value
}
