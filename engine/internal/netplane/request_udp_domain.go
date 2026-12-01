package netplane

import (
	"encoding/binary"
	"net/netip"

	"dev.vilox/engine/internal/vpntunnel"
)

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
