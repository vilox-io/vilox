package vpntunnel

import "encoding/binary"

// PacketIOProducer commits original packets before device-to-stack delivery
// and at the original stack-to-device write boundary. Socket queues cannot
// hide packets from this producer's committed finite journal prefix.
const PacketIOProducer = "vpn_tun_packet_io_v1"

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
