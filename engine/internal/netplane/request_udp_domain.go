package netplane

import (
	"encoding/binary"
	"hash/crc32"

	"dev.vilox/engine/internal/vpntunnel"
	"github.com/miekg/dns"
)

func nativePacketRetainable(event vpntunnel.Event) bool {
	f := event.Packet
	d := event.Destination
	return event.Kind == "tun_packet" && d.Source == "" && d.OriginalDestination == "" && d.Protocol == "" &&
		d.NativeConnectionID == "" && d.Host == "" && d.ServerName == "" && len(d.ALPN) == 0 &&
		event.ActualDestination == "" && event.PacketSource == "" && event.Error == "" &&
		event.Relay == nil && event.TCPInspection == nil && f != nil && f.Producer == vpntunnel.PacketIOProducer &&
		(f.Direction == "device_to_upstream" || f.Direction == "upstream_to_device") &&
		len(f.Payload) > 0 && len(f.Payload) <= 65575 && f.Size == int64(len(f.Payload)) && f.Transferred >= 0 && f.Transferred <= f.Size
}

func nativeOutsideHTTPRequestDomain(event vpntunnel.Event) bool {
	if event.EmptyBeforeApplication() {
		return true
	}
	if !nativePacketRetainable(event) || !event.Packet.Complete || event.Packet.IOError != "" || event.Packet.Transferred != event.Packet.Size {
		return false
	}
	udp := completeUDPPacket(event.Packet.Payload)
	if udp == nil {
		return false
	}
	if stunBindingDatagram(udp[8:]) {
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
