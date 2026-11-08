// Stack assembly and thin forwarder adapters adapted from
// github.com/xjasonlyu/tun2socks/v2 v2.6.0, core/{stack,tcp,udp,nic,route}.go.
// gVisor and option.WithDefault remain the same pinned dependencies. The stack
// handle is retained before the first fallible option so Tunnel owns cleanup.
//
// MIT License
//
// Copyright (c) 2019 Jason Lyu
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package vpntunnel

import (
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/option"
	glog "gvisor.dev/gvisor/pkg/log"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

func (t *Tunnel) configureStack() error {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4, icmp.NewProtocol6},
	})
	t.stack = s
	nicID := s.NextNICID()
	if err := option.WithDefault()(s); err != nil {
		return err
	}
	t.installForwarders()
	if err := s.CreateNICWithOptions(nicID, t.link, stack.NICOptions{Disabled: false, QDisc: nil}); err != nil {
		return fmt.Errorf("create NIC: %s", err)
	}
	if err := s.SetPromiscuousMode(nicID, true); err != nil {
		return fmt.Errorf("set promiscuous mode: %s", err)
	}
	if err := s.SetSpoofing(nicID, true); err != nil {
		return fmt.Errorf("set spoofing: %s", err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nicID}, {Destination: header.IPv6EmptySubnet, NIC: nicID}})
	// The previous core.Config supplied no multicast groups or extra options.
	return nil
}

func (t *Tunnel) installForwarders() {
	s := t.stack
	// Preserve tun2socks v2.6.0's default window and maxConnAttempts values.
	tcpForwarder := tcp.NewForwarder(s, 0, 2<<10, func(request *tcp.ForwarderRequest) {
		var queue waiter.Queue
		id := request.ID()
		if t.isVirtualDNS(id.LocalAddress) && id.LocalPort != 53 {
			t.refuseDNSService(request)
			return
		}
		endpoint, err := request.CreateEndpoint(&queue)
		if err != nil {
			request.Complete(true)
			glog.Debugf("forward tcp request: %s:%d->%s:%d: %s", id.RemoteAddress, id.RemotePort, id.LocalAddress, id.LocalPort, err)
			return
		}
		defer request.Complete(false)
		err = configureSocket(s, endpoint)
		t.HandleTCP(&stackTCPConn{TCPConn: gonet.NewTCPConn(&queue, endpoint), endpoint: endpoint, id: id})
		if err != nil {
			glog.Debugf("forward tcp request: %s:%d->%s:%d: %s", id.RemoteAddress, id.RemotePort, id.LocalAddress, id.LocalPort, err)
		}
	})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpForwarder.HandlePacket)
	udpForwarder := udp.NewForwarder(s, func(request *udp.ForwarderRequest) {
		var queue waiter.Queue
		id := request.ID()
		endpoint, err := request.CreateEndpoint(&queue)
		if err != nil {
			glog.Debugf("forward udp request: %s:%d->%s:%d: %s", id.RemoteAddress, id.RemotePort, id.LocalAddress, id.LocalPort, err)
			return
		}
		t.HandleUDP(&stackUDPConn{UDPConn: gonet.NewUDPConn(&queue, endpoint), id: id})
	})
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udpForwarder.HandlePacket)
}

func configureSocket(s *stack.Stack, endpoint tcpip.Endpoint) tcpip.Error {
	endpoint.SocketOptions().SetKeepAlive(true)
	idle := tcpip.KeepaliveIdleOption(60 * time.Second)
	if err := endpoint.SetSockOpt(&idle); err != nil {
		return err
	}
	interval := tcpip.KeepaliveIntervalOption(30 * time.Second)
	if err := endpoint.SetSockOpt(&interval); err != nil {
		return err
	}
	if err := endpoint.SetSockOptInt(tcpip.KeepaliveCountOption, 9); err != nil {
		return err
	}
	var send tcpip.TCPSendBufferSizeRangeOption
	if err := s.TransportProtocolOption(header.TCPProtocolNumber, &send); err == nil {
		endpoint.SocketOptions().SetSendBufferSize(int64(send.Default), false)
	}
	var receive tcpip.TCPReceiveBufferSizeRangeOption
	if err := s.TransportProtocolOption(header.TCPProtocolNumber, &receive); err == nil {
		endpoint.SocketOptions().SetReceiveBufferSize(int64(receive.Default), false)
	}
	return nil
}

type stackTCPConn struct {
	*gonet.TCPConn
	endpoint tcpip.Endpoint
	id       stack.TransportEndpointID
}

func (c *stackTCPConn) ID() *stack.TransportEndpointID { return &c.id }

// gonet.CloseWrite converts tcpip.Error to a new string error. Keep the same
// endpoint's typed shutdown result so pump can apply its bidirectional-EOF
// rule to ErrNotConnected without treating read/write failures as shutdowns.
func (c *stackTCPConn) CloseWrite() error {
	if err := c.endpoint.Shutdown(tcpip.ShutdownWrite); err != nil {
		return &net.OpError{Op: "close", Net: "tcp", Source: c.LocalAddr(), Addr: c.RemoteAddr(), Err: &tcpShutdownError{cause: err}}
	}
	return nil
}

type tcpShutdownError struct{ cause tcpip.Error }

func (e *tcpShutdownError) Error() string { return e.cause.String() }

func (e *tcpShutdownError) Is(target error) bool {
	_, disconnected := e.cause.(*tcpip.ErrNotConnected)
	return disconnected && target == syscall.ENOTCONN
}

type stackUDPConn struct {
	*gonet.UDPConn
	id stack.TransportEndpointID
}

func (c *stackUDPConn) ID() *stack.TransportEndpointID { return &c.id }
