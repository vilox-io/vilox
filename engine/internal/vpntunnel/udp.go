package vpntunnel

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
)

// PacketIOProducer commits original packets before device-to-stack delivery
// and at the original stack-to-device write boundary. Socket queues cannot
// hide packets from this producer's committed finite journal prefix.
const PacketIOProducer = "vpn_tun_packet_io_v1"

const UDPSetupProducer = "go_vpn_udp_setup_v1"
const UDPSetupDialFailed = "socket_dial_failed"
const UDPSetupPublicationFailed = "opened_event_publication_failed"

// Setup facts describe a boundary before either datagram copy is admitted.
// Original TUN packets have their own journal; no queue emptiness, payload
// delivery or successful network connection is inferred from these facts.
type UDPSetupFacts struct {
	Producer      string `json:"producer"`
	SourceID      string `json:"sourceId"`
	Phase         string `json:"phase"`
	PacketSource  string `json:"packetSource"`
	RemoteSocket  string `json:"remoteSocket"`
	ApplicationIO string `json:"applicationIO"`
}

func (e Event) RetainableUDPSetup() bool {
	f := e.UDPSetup
	destination, destinationErr := netip.ParseAddrPort(e.Destination.OriginalDestination)
	source, sourceErr := netip.ParseAddrPort(e.Destination.Source)
	actual, actualErr := netip.ParseAddrPort(e.ActualDestination)
	if e.Kind != "udp_failed" || e.Error == "" || e.Destination.Protocol != "udp" || e.Destination.NativeConnectionID != "" ||
		e.Destination.Host != "" || e.Destination.ServerName != "" || len(e.Destination.ALPN) != 0 ||
		destinationErr != nil || sourceErr != nil || actualErr != nil || destination.Port() == 0 || source.Port() == 0 || actual.Port() == 0 ||
		destination.Addr().Zone() != "" || source.Addr().Zone() != "" || actual.Addr().Zone() != "" ||
		e.Packet != nil || e.PacketSource != "" || e.Relay != nil || e.TCPInspection != nil || e.ClientStream != nil || e.UDPRelay != nil || e.DNSExchange != nil || e.DNSRead != nil ||
		f == nil || f.Producer != UDPSetupProducer || !validNativeConnectionID(f.SourceID) || f.PacketSource != PacketIOProducer || f.ApplicationIO != "not_started" {
		return false
	}
	switch f.Phase {
	case UDPSetupDialFailed:
		return f.RemoteSocket == "not_created" || f.RemoteSocket == "created"
	case UDPSetupPublicationFailed:
		return f.RemoteSocket == "created"
	default:
		return false
	}
}

type PacketFacts struct {
	Producer    string `json:"producer"`
	Direction   string `json:"direction"`
	Payload     []byte `json:"payload"`
	Size        int64  `json:"size"`
	Complete    bool   `json:"complete"`
	Transferred int64  `json:"transferred"`
	IOError     string `json:"ioError,omitempty"`
}

// TCP and ICMP have their existing owners. UDP, fragments, unknown IP headers
// and unknown transport types retain their original packet for Engine review.
func packetObservationRequired(raw []byte) bool {
	if len(raw) >= 20 && raw[0]>>4 == 4 {
		header := int(raw[0]&15) * 4
		if header >= 20 && header <= len(raw) && int(binary.BigEndian.Uint16(raw[2:4])) == len(raw) &&
			binary.BigEndian.Uint16(raw[6:8])&0xbfff == 0 && (raw[9] == 6 || raw[9] == 1) {
			return false
		}
	}
	if len(raw) >= 40 && raw[0]>>4 == 6 && int(binary.BigEndian.Uint16(raw[4:6]))+40 == len(raw) &&
		(raw[6] == 6 || raw[6] == 58) {
		return false
	}
	return true
}

func (t *Tunnel) observePacket(direction string, raw []byte, transferred int, ioErr error) error {
	if !packetObservationRequired(raw) {
		return nil
	}
	facts := &PacketFacts{Producer: PacketIOProducer, Direction: direction, Payload: raw, Size: int64(len(raw)),
		Transferred: int64(transferred), Complete: ioErr == nil && transferred == len(raw)}
	if ioErr != nil {
		facts.IOError = ioErr.Error()
	}
	return t.publish(Event{Kind: "tun_packet", Packet: facts})
}

// UDPRelayFacts describes the original failing copy operation. It does not
// prove either socket queue empty, delivery, or a natural end of UDP traffic.
const UDPRelayProducer = "go_vpn_udp_relay_retirement_v1"

type UDPRelayFacts struct {
	Producer           string `json:"producer"`
	SourceID           string `json:"sourceId"`
	Direction          string `json:"direction"`
	ReadSource         string `json:"readSource"`
	PacketSource       string `json:"packetSource"`
	ReadOperations     int64  `json:"readOperations"`
	ReadDatagrams      int64  `json:"readDatagrams"`
	ReadBytes          int64  `json:"readBytes"`
	WrittenDatagrams   int64  `json:"writtenDatagrams"`
	WrittenBytes       int64  `json:"writtenBytes"`
	UnforwardedBytes   int64  `json:"unforwardedBytes"`
	LastReadBytes      int64  `json:"lastReadBytes"`
	LastReadResult     string `json:"lastReadResult"`
	LastReadError      string `json:"lastReadError,omitempty"`
	LastWriteAttempted bool   `json:"lastWriteAttempted"`
	LastWrittenBytes   int64  `json:"lastWrittenBytes"`
	LastWriteError     string `json:"lastWriteError,omitempty"`
	// Set only when the virtual resolver's UDP response was read in full and
	// the original write to the device failed before transferring any bytes.
	UndeliveredDNSResponse []byte `json:"undeliveredDNSResponse,omitempty"`
	// Only a Read begun after an actual successful Close return has this fact.
	// A Close fence preceding our observation of an in-flight Read is insufficient.
	ReadBeganAfterCloseAttempt uint64        `json:"readBeganAfterCloseAttempt"`
	Close                      UDPCloseFacts `json:"close"`
	DeviceQueue                string        `json:"deviceQueue"`
	RemoteQueue                string        `json:"remoteQueue"`
}

type UDPCloseFacts struct {
	Attempts               uint64 `json:"attempts"`
	Completed              uint64 `json:"completed"`
	FirstSuccessfulAttempt uint64 `json:"firstSuccessfulAttempt"`
	FirstSuccessfulReason  string `json:"firstSuccessfulReason,omitempty"`
	Error                  string `json:"error,omitempty"`
}

// Every existing Close of this original object is observed, including owner
// Stop, the opposite copy's retirement, and finish. No Close is added or joined.
type udpObservedConn struct {
	net.Conn
	mu         sync.Mutex
	closeFacts UDPCloseFacts
}

func (c *udpObservedConn) Close() error { return c.closeWithReason("connection_owner") }

func (c *udpObservedConn) closeWithReason(reason string) error {
	c.mu.Lock()
	c.closeFacts.Attempts++
	attempt := c.closeFacts.Attempts
	c.mu.Unlock()
	err := c.Conn.Close()
	c.mu.Lock()
	c.closeFacts.Completed++
	if err == nil && c.closeFacts.FirstSuccessfulAttempt == 0 {
		c.closeFacts.FirstSuccessfulAttempt = attempt
		c.closeFacts.FirstSuccessfulReason = reason
	}
	if err != nil {
		if c.closeFacts.Error == "" {
			c.closeFacts.Error = err.Error()
		} else {
			c.closeFacts.Error = errors.Join(errors.New(c.closeFacts.Error), err).Error()
		}
	}
	c.mu.Unlock()
	return err
}

func (c *udpObservedConn) closedSnapshot() UDPCloseFacts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeFacts
}

// Retainability checks the private producer contract, never protocol relevance.
func (e Event) RetainableUDPRelay() bool {
	f := e.UDPRelay
	if e.Kind != "udp_failed" || e.Error == "" || e.Destination.Protocol != "udp" || e.UDPSetup != nil ||
		e.Destination.NativeConnectionID != "" || f == nil || f.Producer != UDPRelayProducer ||
		!validNativeConnectionID(f.SourceID) || f.PacketSource != PacketIOProducer ||
		f.DeviceQueue != "original_packets_prejournaled_not_proven_empty" || f.RemoteQueue != "unobserved" ||
		f.ReadOperations < 1 || f.ReadDatagrams < 0 || f.ReadDatagrams > f.ReadOperations || f.ReadBytes < 0 ||
		f.WrittenDatagrams < 0 || f.WrittenDatagrams > f.ReadDatagrams || f.WrittenBytes < 0 ||
		f.UnforwardedBytes < 0 || f.WrittenBytes+f.UnforwardedBytes != f.ReadBytes ||
		f.LastReadBytes < 0 || f.LastReadBytes > f.ReadBytes || f.LastWrittenBytes < 0 || f.LastWrittenBytes > f.LastReadBytes ||
		f.Close.Completed > f.Close.Attempts || f.Close.FirstSuccessfulAttempt > f.Close.Attempts ||
		f.ReadBeganAfterCloseAttempt > f.Close.Attempts {
		return false
	}
	if !(f.Direction == "device_to_upstream" && f.ReadSource == "gonet_udp_adapter" ||
		f.Direction == "upstream_to_device" && f.ReadSource == "protected_udp_socket") {
		return false
	}
	if (f.Close.FirstSuccessfulAttempt == 0) != (f.Close.FirstSuccessfulReason == "") ||
		f.Close.FirstSuccessfulAttempt != 0 && f.Close.Completed == 0 ||
		f.ReadBeganAfterCloseAttempt != 0 && f.Close.FirstSuccessfulAttempt != f.ReadBeganAfterCloseAttempt {
		return false
	}
	if len(f.UndeliveredDNSResponse) != 0 &&
		(f.Direction != "upstream_to_device" || f.LastReadResult != "data" || !f.LastWriteAttempted ||
			f.LastWrittenBytes != 0 || int64(len(f.UndeliveredDNSResponse)) != f.LastReadBytes ||
			len(f.UndeliveredDNSResponse) > 65535) {
		return false
	}
	switch f.LastReadResult {
	case "data":
		if f.LastReadError != "" || !f.LastWriteAttempted || f.LastWriteError == "" {
			return false
		}
	case "eof", "closed", "read_error":
		if f.LastReadError == "" || f.LastWriteAttempted || f.LastWrittenBytes != 0 || f.LastWriteError != "" {
			return false
		}
	default:
		return false
	}
	return true
}

func udpReadResult(err error) string {
	switch {
	case err == nil:
		return "data"
	case errors.Is(err, io.EOF):
		return "eof"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	default:
		return "read_error"
	}
}
