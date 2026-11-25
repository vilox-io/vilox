package vpncarrier

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

const (
	Version          = 1
	MTU              = 1500
	MaxHandshakeSize = 16384
)

func readFrame(reader io.Reader, buffer []byte, maximum int) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > uint32(maximum) {
		return nil, errors.New("VPN_CARRIER_FRAME_LENGTH_INVALID")
	}
	if int(size) > len(buffer) {
		return nil, io.ErrShortBuffer
	}
	frame := buffer[:int(size)]
	_, err := io.ReadFull(reader, frame)
	return frame, err
}

func writeFrame(writer io.Writer, frame []byte) error {
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(frame)))
	for _, part := range [][]byte{header[:], frame} {
		for len(part) != 0 {
			n, err := writer.Write(part)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			part = part[n:]
		}
	}
	return nil
}

// Validate the IP length independently of the frame so concatenated packets,
// truncated headers and a dishonest length cannot become a netstack packet.
func validatePacket(packet []byte) error {
	if len(packet) < 20 || len(packet) > MTU {
		return errors.New("VPN_CARRIER_IP_LENGTH_INVALID")
	}
	switch packet[0] >> 4 {
	case 4:
		header := int(packet[0]&15) * 4
		if header < 20 || header > len(packet) || int(binary.BigEndian.Uint16(packet[2:4])) != len(packet) {
			return errors.New("VPN_CARRIER_IPV4_LENGTH_INVALID")
		}
	case 6:
		if len(packet) < 40 || int(binary.BigEndian.Uint16(packet[4:6]))+40 != len(packet) {
			return errors.New("VPN_CARRIER_IPV6_LENGTH_INVALID")
		}
	default:
		return errors.New("VPN_CARRIER_IP_VERSION_INVALID")
	}
	return nil
}

type packetStream struct {
	conn      net.Conn
	active    chan struct{}
	activate  sync.Once
	readMu    sync.Mutex
	writeMu   sync.Mutex
	closeOnce sync.Once
	stateMu   sync.Mutex
	closed    bool
	closeErr  error
}

func (p *packetStream) Read(buffer []byte) (int, error) {
	<-p.active
	p.readMu.Lock()
	defer p.readMu.Unlock()
	packet, err := readFrame(p.conn, buffer, MTU)
	if err == nil {
		err = validatePacket(packet)
	}
	if err != nil {
		return 0, err
	}
	return len(packet), nil
}

func (p *packetStream) Write(packet []byte) (int, error) {
	<-p.active
	if err := validatePacket(packet); err != nil {
		return 0, err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if err := writeFrame(p.conn, packet); err != nil {
		return 0, err
	}
	return len(packet), nil
}

func (p *packetStream) Close() error {
	p.closeOnce.Do(func() {
		err := p.conn.Close()
		closed := err == nil || errors.Is(err, net.ErrClosed)
		if secure, ok := p.conn.(*tls.Conn); ok && err != nil {
			// TLS Close can report a failed close_notify after releasing TCP.
			// Confirm closure at the socket while retaining the TLS error.
			socketErr := secure.NetConn().Close()
			closed = socketErr == nil || errors.Is(socketErr, net.ErrClosed)
			if !closed {
				err = errors.Join(err, socketErr)
			}
		}
		p.stateMu.Lock()
		p.closeErr, p.closed = err, closed
		p.stateMu.Unlock()
		// Construction attaches the packet readers before the ACK. A failed
		// handshake must also release those readers so Wait can join them.
		p.activate.Do(func() { close(p.active) })
	})
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.closeErr
}

func (p *packetStream) Closed() bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.closed
}
