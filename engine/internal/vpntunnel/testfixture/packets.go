package testfixture

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// This packet device substitutes only TUN I/O. Two independent gVisor stacks
// still produce and consume actual IP/TCP/UDP packets, including TCP handshakes.
type PacketDevice struct {
	input               chan []byte
	client              *channel.Endpoint
	done                chan struct{}
	once                sync.Once
	Frames, SYN, SYNACK atomic.Int64
}

func (d *PacketDevice) inspect(raw []byte) {
	d.Frames.Add(1)
	ip := header.IPv4(raw)
	if len(raw) >= header.IPv4MinimumSize && ip.TransportProtocol() == header.TCPProtocolNumber {
		segment := header.TCP(ip.Payload())
		if segment.Flags()&header.TCPFlagSyn != 0 {
			if segment.Flags()&header.TCPFlagAck != 0 {
				d.SYNACK.Add(1)
			} else {
				d.SYN.Add(1)
			}
		}
	}
}
func (d *PacketDevice) Read(out []byte) (int, error) {
	select {
	case <-d.done:
		return 0, io.EOF
	case raw := <-d.input:
		d.inspect(raw)
		if len(raw) > len(out) {
			return 0, io.ErrShortBuffer
		}
		return copy(out, raw), nil
	}
}
func (d *PacketDevice) Write(raw []byte) (int, error) {
	select {
	case <-d.done:
		return 0, net.ErrClosed
	default:
	}
	d.inspect(raw)
	packet := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte{}, raw...))})
	d.client.InjectInbound(ipv4.ProtocolNumber, packet)
	packet.DecRef()
	return len(raw), nil
}
func (d *PacketDevice) Close() error { d.once.Do(func() { close(d.done) }); return nil }

func ClientPackets(t *testing.T) (*stack.Stack, *PacketDevice) {
	t.Helper()
	link := channel.New(128, 1500, "")
	s := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	if err := s.CreateNIC(1, link); err != nil {
		t.Fatal(err)
	}
	address := tcpip.AddrFrom4([4]byte{10, 0, 0, 2})
	if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddressWithPrefix{Address: address, PrefixLen: 24}}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	d := &PacketDevice{input: make(chan []byte, 128), client: link, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			packet := link.ReadContext(ctx)
			if packet == nil {
				return
			}
			raw := packet.ToBuffer()
			copyRaw := append([]byte{}, raw.Flatten()...)
			raw.Release()
			packet.DecRef()
			select {
			case d.input <- copyRaw:
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		d.Close()
		link.Close()
		s.Close()
		<-finished
		s.Wait()
	})
	return s, d
}
