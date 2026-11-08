package vpntunnel

import (
	"errors"
	"net/netip"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// AdvertisedDNSAddresses is the service-address contract shared by the Android
// and Harmony native VPN producers. Callers explicitly install it in Config.
func AdvertisedDNSAddresses() []netip.Addr {
	return []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("2001:db8::2")}
}

func validateDNSService(config Config) error {
	if len(config.VirtualDNSAddresses) == 0 {
		return nil
	}
	resolver, err := netip.ParseAddrPort(config.DNSAddress)
	if err != nil || resolver.Port() == 0 || resolver.Addr().Zone() != "" {
		return errors.New("VIRTUAL_DNS_LITERAL_RESOLVER_REQUIRED")
	}
	for _, address := range config.VirtualDNSAddresses {
		if !address.IsValid() || address.Zone() != "" {
			return errors.New("VIRTUAL_DNS_SERVICE_ADDRESS_INVALID")
		}
	}
	return nil
}

func (t *Tunnel) isVirtualDNS(address tcpip.Address) bool {
	for _, configured := range t.config.VirtualDNSAddresses {
		if configured.String() == address.String() {
			return true
		}
	}
	return false
}

func (t *Tunnel) refuseDNSService(request *tcp.ForwarderRequest) {
	<-t.ready
	t.mu.Lock()
	if t.parent.Err() != nil {
		t.recordRetirementLocked(retirementParentCancelled)
	}
	if t.closed {
		t.mu.Unlock()
		request.Complete(false)
		return
	}
	// This forwarder has no accepted connection to own its publication. Join
	// the service producer under the same admission fence as transport relays.
	t.wg.Add(1)
	t.mu.Unlock()
	defer t.wg.Done()
	id := request.ID()
	// Complete(true) rejects the SYN without creating an endpoint or dispatching
	// a socket. TUN write failures retain their independent tun_io_failed fact.
	request.Complete(true)
	_ = t.publish(Event{Kind: "dns_service_refused", Destination: transportDestination(&id, "tcp")})
}
