package netplane

import (
	"encoding/binary"
	"hash/crc32"
	"io"
	"net/netip"
	"strings"

	"dev.vilox/engine/internal/vpntunnel"
	"github.com/miekg/dns"
)

// Retention admits independently verifiable source facts, not protocol-domain
// exclusion. Every consumer applies its own relevance and loss checks later.
func nativePreapplicationRetainable(event vpntunnel.Event) bool {
	if event.DNSWrite != nil {
		return event.RetainableDNSWrite()
	}
	if event.UDPSetup != nil {
		return event.RetainableUDPSetup()
	}
	return event.EmptyBeforeApplication() || event.CarrierClosedBeforePayload() || nativePacketRetainable(event) || event.RetainableClientStream() ||
		event.RetainableUDPRelay() || event.RetainableDNSExchange() || event.RetainableDNSRead()
}

func nativePacketRetainable(event vpntunnel.Event) bool {
	f := event.Packet
	d := event.Destination
	return event.Kind == "tun_packet" && d.Source == "" && d.OriginalDestination == "" && d.Protocol == "" &&
		d.NativeConnectionID == "" && d.Host == "" && d.ServerName == "" && len(d.ALPN) == 0 &&
		event.ActualDestination == "" && event.PacketSource == "" && event.Error == "" &&
		event.Relay == nil && event.TCPInspection == nil && event.DNSExchange == nil && event.DNSRead == nil && event.UDPSetup == nil && f != nil && f.Producer == vpntunnel.PacketIOProducer &&
		(f.Direction == "device_to_upstream" || f.Direction == "upstream_to_device") &&
		len(f.Payload) > 0 && len(f.Payload) <= 65575 && f.Size == int64(len(f.Payload)) && f.Transferred >= 0 && f.Transferred <= f.Size
}

func nativeOutsideHTTPRequestDomain(event vpntunnel.Event) bool {
	if event.DNSWrite != nil {
		return nativeDNSWriteOutsideRequestDomain(event)
	}
	if event.UDPSetup != nil {
		// This is only the typed pre-payload dial notification. Failed event
		// publication still carries a source gap, and each original TUN packet
		// keeps its own finite protocol/loss decision.
		return event.RetainableUDPSetup() && event.UDPSetup.Phase == vpntunnel.UDPSetupDialFailed
	}
	if nativeDNSExchangeOutsideRequestDomain(event) || nativeDNSReadControlOutsideRequestDomain(event) ||
		nativeVirtualDNSRelayOutsideRequestDomain(event) {
		return true
	}
	if event.DNSExchange != nil || event.DNSRead != nil {
		return false
	}
	if event.EmptyBeforeApplication() {
		return true
	}
	if !nativePacketComplete(event) {
		return false
	}
	if completeMLDv2Report(event.Packet.Payload) {
		return true
	}
	udp := completeUDPPacket(event.Packet.Payload)
	if udp == nil {
		return false
	}
	if stunBindingDatagram(udp[8:]) || rtcpReceiverReportDatagram(udp[8:]) {
		return true
	}
	if ntpClientRequestDatagram(event.Packet.Direction, udp) {
		return true
	}
	// The existing DNS service contract is additionally checked against the
	// complete original message grammar; port 53 alone never excludes bytes.
	flags := uint16(0)
	if len(udp) >= 20 {
		flags = binary.BigEndian.Uint16(udp[10:12])
	}
	isDNS := event.Packet.Direction == "device_to_upstream" && binary.BigEndian.Uint16(udp[2:4]) == 53 && flags&0x8000 == 0 ||
		event.Packet.Direction == "upstream_to_device" && binary.BigEndian.Uint16(udp[:2]) == 53 && flags&0x8000 != 0
	return isDNS && completeDNSDatagram(udp[8:])
}

func nativeDNSWriteOutsideRequestDomain(event vpntunnel.Event) bool {
	if !event.RetainableDNSWrite() {
		return false
	}
	endpoint, valid := nativeDNSDestination(event.Destination)
	if !valid || endpoint.Port() != 53 || !nativeVirtualDNSAddress(endpoint.Addr()) {
		return false
	}
	facts := event.DNSWrite
	if !completeDNSDatagram(facts.Query) || !completeDNSDatagram(facts.Answer) {
		return false
	}
	var query, answer dns.Msg
	if query.Unpack(facts.Query) != nil || answer.Unpack(facts.Answer) != nil ||
		query.Response || !answer.Response || query.Id != answer.Id ||
		len(query.Question) != 1 || len(answer.Question) != 1 {
		return false
	}
	q, a := query.Question[0], answer.Question[0]
	return q.Qtype == a.Qtype && q.Qclass == a.Qclass && strings.EqualFold(q.Name, a.Name)
}

// A complete NTP client request is a finite UDP application message. It
// cannot later become part of an HTTP/1, HTTP/2 or TLS request stream.
func ntpClientRequestDatagram(direction string, udp []byte) bool {
	if direction != "device_to_upstream" || len(udp) < 48 || binary.BigEndian.Uint16(udp[2:4]) != 123 {
		return false
	}
	message := udp[8:]
	version := message[0] >> 3 & 7
	mode := message[0] & 7
	return (version == 3 || version == 4) && mode == 3
}

// A resolver error does not make a known DNS query an HTTP request. Keep the
// original error and exact query in evidence; absent/partial queries, failed
// answer writes and unknown source-read errors have no such exclusion.
func nativeDNSExchangeOutsideRequestDomain(event vpntunnel.Event) bool {
	if !event.RetainableDNSExchange() {
		return false
	}
	endpoint, valid := nativeDNSDestination(event.Destination)
	query := event.DNSExchange.Query
	return valid && nativeVirtualDNSAddress(endpoint.Addr()) && endpoint.Port() == 53 &&
		len(query) >= 12 && binary.BigEndian.Uint16(query[2:4])&0x8000 == 0 && completeDNSDatagram(query)
}

// This source-read notification contains no payload. Its original TUN packets
// have independent immutable grammar/loss checks; it cannot erase those gaps.
func nativeDNSReadControlOutsideRequestDomain(event vpntunnel.Event) bool {
	if !event.RetainableDNSRead() {
		return false
	}
	endpoint, valid := nativeDNSDestination(event.Destination)
	f := event.DNSRead
	return valid && endpoint.Port() == 53 && nativeVirtualDNSAddress(endpoint.Addr()) && f.ReadBytes == 0 &&
		(f.ReadResult == "eof" || f.ReadResult == "closed")
}

// The resolver address is allocated by the tunnel. Keep the actual failed
// response and the write failure in evidence. Only a complete DNS response or
// a verified terminal notification is outside the HTTP request domain.
func nativeVirtualDNSRelayOutsideRequestDomain(event vpntunnel.Event) bool {
	if !event.RetainableUDPRelay() || event.Packet != nil || event.Relay != nil || event.TCPInspection != nil ||
		event.ClientStream != nil || event.ActualDestination != "" || event.PacketSource != "" ||
		event.DNSExchange != nil || event.DNSRead != nil {
		return false
	}
	endpoint, valid := nativeDNSDestination(event.Destination)
	if !valid || endpoint.Port() != 53 || !nativeVirtualDNSAddress(endpoint.Addr()) {
		return false
	}
	response := event.UDPRelay.UndeliveredDNSResponse
	return nativeUDPRelayControlOutsideRequestDomain(event) ||
		len(response) >= 12 && binary.BigEndian.Uint16(response[2:4])&0x8000 != 0 && completeDNSDatagram(response)
}

// A retained complete TUN packet is a finite producer unit. Its unknown
// protocol affects its publication window, not every later capture window.
func nativePacketComplete(event vpntunnel.Event) bool {
	if !nativePacketRetainable(event) || !event.Packet.Complete || event.Packet.IOError != "" || event.Packet.Transferred != event.Packet.Size {
		return false
	}
	raw := event.Packet.Payload
	if raw[0]>>4 == 4 && len(raw) >= 20 {
		header := int(raw[0]&15) * 4
		return header >= 20 && header <= len(raw) && int(binary.BigEndian.Uint16(raw[2:4])) == len(raw) && internetChecksumValid(raw[:header])
	}
	return raw[0]>>4 == 6 && len(raw) >= 40 && int(binary.BigEndian.Uint16(raw[4:6])) == len(raw)-40
}

// A complete nonfragmented UDP packet is an independent finite producer unit.
// Unknown payloads still gap their own window; they do not extend it to later
// or earlier committed prefixes. Fragment/unknown-extension state can span
// packets and is never bounded by this shortcut.
func nativePacketOutsideWindow(event vpntunnel.Event, sequence, after, through int64) bool {
	if sequence > after && sequence <= through || !nativePacketComplete(event) {
		return false
	}
	return completeUDPPacket(event.Packet.Payload) != nil || completeMLDv2Report(event.Packet.Payload)
}

// The relay's zero-byte read notification adds no original request bytes.
// The packet producer journals those independently before stack delivery,
// including packets left queued when one copy closes its peer.
func nativeUDPRelayControlOutsideRequestDomain(event vpntunnel.Event) bool {
	if !event.RetainableUDPRelay() || event.Packet != nil || event.Relay != nil || event.TCPInspection != nil ||
		event.ActualDestination != "" || event.PacketSource != "" || event.DNSExchange != nil || event.DNSRead != nil {
		return false
	}
	destination, destinationErr := netip.ParseAddrPort(event.Destination.OriginalDestination)
	source, sourceErr := netip.ParseAddrPort(event.Destination.Source)
	if destinationErr != nil || sourceErr != nil || destination.Port() == 0 || source.Port() == 0 ||
		destination.Addr().Zone() != "" || source.Addr().Zone() != "" || event.Destination.Host != "" ||
		event.Destination.ServerName != "" || len(event.Destination.ALPN) != 0 {
		return false
	}
	f := event.UDPRelay
	if f.LastReadBytes != 0 || f.LastWriteAttempted || f.LastWrittenBytes != 0 ||
		f.UnforwardedBytes != 0 || f.ReadBytes != f.WrittenBytes {
		return false
	}
	if f.Direction == "upstream_to_device" && f.ReadSource == "protected_udp_socket" {
		return true
	}
	return f.Direction == "device_to_upstream" && f.ReadSource == "gonet_udp_adapter" &&
		f.LastReadResult == "eof" && event.Error == io.EOF.Error() && f.LastReadError == event.Error &&
		f.Close.FirstSuccessfulAttempt != 0 && f.Close.FirstSuccessfulReason == "relay_peer_finished" &&
		f.ReadDatagrams == f.WrittenDatagrams
}

// RFC 9777: recognize a complete MLDv2 report with the base Router Alert
// hop-by-hop header. Other IPv6 extensions and unproved control messages keep
// their gaps; an ICMP type byte alone is not a protocol-domain proof.
func completeMLDv2Report(raw []byte) bool {
	if len(raw) < 76 || raw[0]>>4 != 6 || int(binary.BigEndian.Uint16(raw[4:6])) != len(raw)-40 || raw[6] != 0 || raw[7] != 1 {
		return false
	}
	source := netip.AddrFrom16([16]byte(raw[8:24]))
	destination := netip.AddrFrom16([16]byte(raw[24:40]))
	if !(source.IsLinkLocalUnicast() || source.IsUnspecified()) || destination != netip.MustParseAddr("ff02::16") {
		return false
	}
	// Eight-byte Hop-by-Hop header for ICMPv6, with aligned Router Alert
	// value zero and zero-length PadN in either order.
	switch [8]byte(raw[40:48]) {
	case [8]byte{58, 0, 5, 2, 0, 0, 1, 0}, [8]byte{58, 0, 1, 0, 5, 2, 0, 0}:
	default:
		return false
	}
	report := raw[48:]
	pseudo := append(append([]byte{}, raw[8:40]...), 0, 0, byte(len(report)>>8), byte(len(report)), 0, 0, 0, 58)
	if report[0] != 143 || report[1] != 0 || binary.BigEndian.Uint16(report[4:6]) != 0 || !internetChecksumValid(pseudo, report) {
		return false
	}
	count := int(binary.BigEndian.Uint16(report[6:8]))
	offset := 8
	for i := 0; i < count; i++ {
		if len(report)-offset < 20 || report[offset] < 1 || report[offset] > 6 || report[offset+1] != 0 {
			return false
		}
		group := netip.AddrFrom16([16]byte(report[offset+4 : offset+20]))
		sources := int(binary.BigEndian.Uint16(report[offset+2 : offset+4]))
		next := offset + 20 + 16*sources
		if !group.IsMulticast() || next > len(report) {
			return false
		}
		for at := offset + 20; at < next; at += 16 {
			address := netip.AddrFrom16([16]byte(report[at : at+16]))
			if address.IsMulticast() || address.IsUnspecified() {
				return false
			}
		}
		offset = next
	}
	return count > 0 && offset == len(report)
}

// No fragments, IP options or IPv6 extension-header guesses. Keep unknown or
// truncated original packets as gaps even when their available tail is STUN.
func completeUDPPacket(raw []byte) []byte {
	var udp, pseudo []byte
	ipv6 := false
	if len(raw) >= 28 && raw[0] == 0x45 {
		if int(binary.BigEndian.Uint16(raw[2:4])) != len(raw) || binary.BigEndian.Uint16(raw[6:8])&0xbfff != 0 ||
			raw[9] != 17 || !internetChecksumValid(raw[:20]) {
			return nil
		}
		udp = raw[20:]
		pseudo = append(append([]byte{}, raw[12:20]...), 0, 17, byte(len(udp)>>8), byte(len(udp)))
	} else if len(raw) >= 48 && raw[0]>>4 == 6 {
		if int(binary.BigEndian.Uint16(raw[4:6])) != len(raw)-40 || raw[6] != 17 {
			return nil
		}
		ipv6 = true
		udp = raw[40:]
		pseudo = append(append([]byte{}, raw[8:40]...), 0, 0, byte(len(udp)>>8), byte(len(udp)), 0, 0, 0, 17)
	} else {
		return nil
	}
	if int(binary.BigEndian.Uint16(udp[4:6])) != len(udp) || binary.BigEndian.Uint16(udp[2:4]) == 0 {
		return nil
	}
	checksum := binary.BigEndian.Uint16(udp[6:8])
	if checksum == 0 && ipv6 || checksum != 0 && !internetChecksumValid(pseudo, udp) {
		return nil
	}
	return udp
}

func internetChecksumValid(parts ...[]byte) bool {
	var sum uint32
	// IP headers and pseudoheaders have even lengths; only the final UDP
	// message may need its final odd octet padded for the checksum.
	for _, raw := range parts {
		for len(raw) >= 2 {
			sum += uint32(binary.BigEndian.Uint16(raw[:2]))
			raw = raw[2:]
		}
		if len(raw) != 0 {
			sum += uint32(raw[0]) << 8
		}
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return sum == 0xffff
}

func completeDNSDatagram(raw []byte) bool {
	if len(raw) < 12 || binary.BigEndian.Uint16(raw[2:4])&0x7840 != 0 || binary.BigEndian.Uint16(raw[4:6]) != 1 {
		return false
	}
	_, offset, err := dns.UnpackDomainName(raw, 12)
	if err != nil || offset+4 > len(raw) {
		return false
	}
	offset += 4 // QTYPE and QCLASS belong to the original question.
	for _, at := range []int{6, 8, 10} {
		count := int(binary.BigEndian.Uint16(raw[at : at+2]))
		for i := 0; i < count; i++ {
			_, next, err := dns.UnpackRR(raw, offset)
			if err != nil || next <= offset || next > len(raw) {
				return false
			}
			offset = next
		}
	}
	return offset == len(raw)
}

// RFC 8489 sections 5/14: recognize only the base Binding method's complete
// message grammar, not an authenticated transaction or a port's protocol. Each
// UDP message stands alone; this says nothing about another message or QUIC.
func stunBindingDatagram(raw []byte) bool {
	if len(raw) < 20 || int(binary.BigEndian.Uint16(raw[2:4])) != len(raw)-20 ||
		(len(raw)-20)%4 != 0 || binary.BigEndian.Uint32(raw[4:8]) != 0x2112a442 {
		return false
	}
	switch binary.BigEndian.Uint16(raw[:2]) {
	case 0x0001, 0x0011, 0x0101, 0x0111:
	default:
		return false
	}
	for offset := 20; offset < len(raw); {
		if len(raw)-offset < 4 {
			return false
		}
		kind := binary.BigEndian.Uint16(raw[offset : offset+2])
		size := int(binary.BigEndian.Uint16(raw[offset+2 : offset+4]))
		next := offset + 4 + ((size + 3) &^ 3)
		if next > len(raw) {
			return false
		}
		// FINGERPRINT is optional, but when present it must be the final
		// attribute and its unkeyed checksum must match the original bytes.
		if kind == 0x8028 && (size != 4 || next != len(raw) ||
			binary.BigEndian.Uint32(raw[offset+4:next]) != crc32.ChecksumIEEE(raw[:offset])^0x5354554e) {
			return false
		}
		offset = next
	}
	return true
}

// RFC 3550 section 6.4.2: one complete RTCP Receiver Report contains the
// common header, reporter SSRC and exactly RC 24-byte reception reports.
// Only this finite datagram is excluded; profile extensions, compound packets,
// SRTCP index/authentication trailers and arbitrary UDP remain unresolved.
// The caller separately validates the original complete IP/UDP envelope.
func rtcpReceiverReportDatagram(raw []byte) bool {
	if len(raw) < 8 || raw[0]>>6 != 2 || raw[1] != 201 ||
		(int(binary.BigEndian.Uint16(raw[2:4]))+1)*4 != len(raw) {
		return false
	}
	bodyEnd := len(raw)
	if raw[0]&0x20 != 0 {
		// P applies only to the final packet (this entire datagram). The last
		// octet counts all padding, including itself; padding values need not
		// be zero. Padding cannot replace the reporter or any report block.
		padding := int(raw[len(raw)-1])
		if padding == 0 || padding > len(raw)-8 {
			return false
		}
		bodyEnd -= padding
	}
	return bodyEnd == 8+24*int(raw[0]&0x1f)
}
