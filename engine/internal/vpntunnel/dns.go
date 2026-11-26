package vpntunnel

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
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
	if (config.DNSExchange == nil) != (config.CancelDNS == nil) {
		return errors.New("VIRTUAL_DNS_EXCHANGE_CANCELLATION_REQUIRED")
	}
	if config.DNSExchange != nil && config.DNSAddress != "" {
		return errors.New("VIRTUAL_DNS_STRATEGY_CONFLICT")
	}
	if len(config.VirtualDNSAddresses) == 0 {
		return nil
	}
	if config.DNSExchange == nil {
		resolver, err := netip.ParseAddrPort(config.DNSAddress)
		if err != nil || resolver.Port() == 0 || resolver.Addr().Zone() != "" {
			return errors.New("VIRTUAL_DNS_LITERAL_RESOLVER_REQUIRED")
		}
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

// DNSExchangeFacts retains the complete original query when the platform
// resolver returns an error. It proves message ownership, never DNS success,
// an answer, socket delivery, queue emptiness, or an empty connection tail.
const PlatformDNSExchangeProducer = "go_vpn_platform_dns_exchange_v1"

type DNSExchangeFacts struct {
	Producer      string `json:"producer"`
	QuerySource   string `json:"querySource"`
	Query         []byte `json:"query"`
	ResolverError string `json:"resolverError"`
}

type dnsExchangeFailure struct {
	facts DNSExchangeFacts
	cause error
}

func (e *dnsExchangeFailure) Error() string { return e.cause.Error() }
func (e *dnsExchangeFailure) Unwrap() error { return e.cause }

func dnsFailureFacts(err error) *DNSExchangeFacts {
	var failure *dnsExchangeFailure
	if errors.As(err, &failure) {
		return &failure.facts
	}
	return nil
}

func (t *Tunnel) resolveDNS(query []byte, source string) ([]byte, error) {
	original := append([]byte(nil), query...)
	answer, err := t.config.DNSExchange(query)
	if err != nil {
		return nil, &dnsExchangeFailure{facts: DNSExchangeFacts{
			Producer: PlatformDNSExchangeProducer, QuerySource: source,
			Query: original, ResolverError: err.Error(),
		}, cause: err}
	}
	return answer, nil
}

// Retainability binds the original failure to its owning resolver call. DNS
// grammar and the exact advertised service tuple are checked by the consumer.
func (e Event) RetainableDNSExchange() bool {
	f := e.DNSExchange
	if f == nil || f.Producer != PlatformDNSExchangeProducer || len(f.Query) == 0 || len(f.Query) > 65535 ||
		f.ResolverError == "" || e.Error != f.ResolverError || e.ActualDestination != "" || e.PacketSource != "" ||
		e.Relay != nil || e.TCPInspection != nil || e.ClientStream != nil || e.Packet != nil || e.UDPRelay != nil || e.DNSRead != nil {
		return false
	}
	return e.Kind == "udp_failed" && e.Destination.Protocol == "udp" && e.Destination.NativeConnectionID == "" && f.QuerySource == "gonet_udp_adapter" ||
		e.Kind == "tcp_failed" && e.Destination.Protocol == "dns" && validNativeConnectionID(e.Destination.NativeConnectionID) && f.QuerySource == "gonet_tcp_adapter"
}

// DNSReadFacts is the original UDP query-reader's terminal observation. TUN
// owns every original packet before this reader. A zero-byte notification does
// not assert that a local close was natural or that either queue was empty.
const PlatformDNSReadProducer = "go_vpn_platform_dns_datagram_read_v1"

type DNSReadFacts struct {
	Producer     string `json:"producer"`
	QuerySource  string `json:"querySource"`
	PacketSource string `json:"packetSource"`
	ReadBytes    int64  `json:"readBytes"`
	ReadResult   string `json:"readResult"`
	ReadError    string `json:"readError"`
}

type dnsReadFailure struct {
	facts DNSReadFacts
	cause error
}

func (e *dnsReadFailure) Error() string { return e.cause.Error() }
func (e *dnsReadFailure) Unwrap() error { return e.cause }
func dnsReadFailureFacts(err error) *DNSReadFacts {
	var failure *dnsReadFailure
	if errors.As(err, &failure) {
		return &failure.facts
	}
	return nil
}
func (e Event) RetainableDNSRead() bool {
	f := e.DNSRead
	return f != nil && f.Producer == PlatformDNSReadProducer && f.QuerySource == "gonet_udp_adapter" &&
		f.PacketSource == PacketIOProducer && f.ReadBytes >= 0 && f.ReadBytes <= 65535 &&
		(f.ReadResult == "eof" || f.ReadResult == "closed" || f.ReadResult == "read_error") && f.ReadError != "" &&
		e.Kind == "udp_failed" && e.Error == f.ReadError && e.Destination.Protocol == "udp" && e.Destination.NativeConnectionID == "" &&
		e.ActualDestination == "" && e.PacketSource == "" && e.Relay == nil && e.TCPInspection == nil &&
		e.ClientStream == nil && e.Packet == nil && e.UDPRelay == nil && e.DNSExchange == nil
}

const PlatformDNSWriteProducer = "go_vpn_platform_dns_datagram_write_v1"

// DNSWriteFacts records the resolver answer that the device socket did not
// accept in full. It makes no claim about packet delivery or queue contents.
type DNSWriteFacts struct {
	Producer     string `json:"producer"`
	Query        []byte `json:"query"`
	Answer       []byte `json:"answer"`
	WrittenBytes int    `json:"writtenBytes"`
	WriteError   string `json:"writeError"`
}

type dnsWriteFailure struct {
	facts DNSWriteFacts
	cause error
}

func (e *dnsWriteFailure) Error() string { return e.cause.Error() }
func (e *dnsWriteFailure) Unwrap() error { return e.cause }

func dnsWriteFailureFacts(err error) *DNSWriteFacts {
	var failure *dnsWriteFailure
	if errors.As(err, &failure) {
		return &failure.facts
	}
	return nil
}

func (e Event) RetainableDNSWrite() bool {
	f := e.DNSWrite
	return f != nil && f.Producer == PlatformDNSWriteProducer &&
		len(f.Query) >= 12 && len(f.Query) <= 65535 && len(f.Answer) >= 12 && len(f.Answer) <= 65535 &&
		f.WrittenBytes >= 0 && f.WrittenBytes <= len(f.Answer) && f.WriteError != "" && e.Error == f.WriteError &&
		e.Kind == "udp_failed" && e.Destination.Protocol == "udp" && e.Destination.NativeConnectionID == "" &&
		e.ActualDestination == "" && e.PacketSource == "" && e.Relay == nil && e.TCPInspection == nil &&
		e.ClientStream == nil && e.Packet == nil && e.UDPRelay == nil && e.UDPSetup == nil && e.DNSExchange == nil && e.DNSRead == nil
}

// The platform accepts one original DNS message and returns one real resolver
// answer. Neither relay interprets records, selects a server, or retries a query.
func (t *Tunnel) exchangeDNSUDP(device net.Conn) error {
	packet := make([]byte, 65535)
	for {
		n, err := device.Read(packet)
		if err != nil {
			return &dnsReadFailure{facts: DNSReadFacts{Producer: PlatformDNSReadProducer,
				QuerySource: "gonet_udp_adapter", PacketSource: PacketIOProducer,
				ReadBytes: int64(n), ReadResult: udpReadResult(err), ReadError: err.Error()}, cause: err}
		}
		answer, err := t.resolveDNS(packet[:n], "gonet_udp_adapter")
		if err != nil {
			return err
		}
		if len(answer) == 0 || len(answer) > 65535 {
			return errors.New("DNS_ANSWER_LENGTH_INVALID")
		}
		written, err := device.Write(answer)
		if err == nil && written != len(answer) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return &dnsWriteFailure{facts: DNSWriteFacts{
				Producer: PlatformDNSWriteProducer, Query: append([]byte(nil), packet[:n]...),
				Answer: answer, WrittenBytes: written, WriteError: err.Error(),
			}, cause: err}
		}
	}
}

func (t *Tunnel) exchangeDNSTCP(device net.Conn) error {
	var header [2]byte
	for {
		n, err := io.ReadFull(device, header[:])
		if err == io.EOF && n == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint16(header[:]))
		if size == 0 {
			return errors.New("DNS_QUERY_LENGTH_INVALID")
		}
		query := make([]byte, size)
		if _, err := io.ReadFull(device, query); err != nil {
			return err
		}
		answer, err := t.resolveDNS(query, "gonet_tcp_adapter")
		if err != nil {
			return err
		}
		if len(answer) == 0 || len(answer) > 65535 {
			return errors.New("DNS_ANSWER_LENGTH_INVALID")
		}
		binary.BigEndian.PutUint16(header[:], uint16(len(answer)))
		if err := writeDNSFrame(device, header[:]); err != nil {
			return err
		}
		if err := writeDNSFrame(device, answer); err != nil {
			return err
		}
	}
}

func writeDNSFrame(out io.Writer, bytes []byte) error {
	for len(bytes) != 0 {
		n, err := out.Write(bytes)
		bytes = bytes[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
