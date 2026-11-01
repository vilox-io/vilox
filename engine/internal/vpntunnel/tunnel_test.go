package vpntunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/http2"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// This packet device substitutes only TUN I/O. Two independent gVisor stacks
// still produce and consume actual IP/TCP/UDP packets, including TCP handshakes.
type packetDevice struct {
	input               chan []byte
	client              *channel.Endpoint
	done                chan struct{}
	once                sync.Once
	frames, syn, synack atomic.Int64
}

func (d *packetDevice) inspect(raw []byte) {
	d.frames.Add(1)
	ip := header.IPv4(raw)
	if len(raw) >= header.IPv4MinimumSize && ip.TransportProtocol() == header.TCPProtocolNumber {
		segment := header.TCP(ip.Payload())
		if segment.Flags()&header.TCPFlagSyn != 0 {
			if segment.Flags()&header.TCPFlagAck != 0 {
				d.synack.Add(1)
			} else {
				d.syn.Add(1)
			}
		}
	}
}
func (d *packetDevice) Read(out []byte) (int, error) {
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
func (d *packetDevice) Write(raw []byte) (int, error) {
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
func (d *packetDevice) Close() error { d.once.Do(func() { close(d.done) }); return nil }

func clientPackets(t *testing.T) (*stack.Stack, *packetDevice) {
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
	d := &packetDevice{input: make(chan []byte, 128), client: link, done: make(chan struct{})}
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

func TestStopClosesActualProxyWhileCONNECTNegotiationIsPending(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	negotiating := make(chan struct{})
	closed := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		request, err := http.ReadRequest(reader)
		if err != nil {
			closed <- err
			return
		}
		if request.Method != "CONNECT" {
			closed <- errors.New("expected CONNECT")
			return
		}
		close(negotiating)
		_, err = reader.ReadByte() // Intentionally never send a proxy response.
		if errors.Is(err, io.EOF) {
			err = nil
		}
		closed <- err
	}()
	client, packets := clientPackets(t)
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: ProxyConnector(listener.Addr().String(), (&net.Dialer{}).DialContext), DialContext: (&net.Dialer{}).DialContext})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		if err := tunnel.Wait(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	handshake := make(chan error, 1)
	go func() {
		handshake <- tls.Client(conn, &tls.Config{ServerName: "observed.fixture", MinVersion: tls.VersionTLS12}).HandshakeContext(ctx)
	}()
	select {
	case <-negotiating:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tunnel.Stop()
	if err := tunnel.Wait(ctx); err != nil {
		t.Fatal("CONNECT blocked actual tunnel retirement", err)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("proxy connection survived stop", ctx.Err())
	}
	if err := <-handshake; err == nil {
		t.Fatal("silent proxy completed a TLS handshake")
	}
}

func TestRawPacketsThroughTCPHTTPAndVerifiedTLSProduceNetplaneEvidence(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Error(err)
		}
	})
	session, err := n.Open(t.Context(), netplane.Session{WorkspaceID: "w", DeviceID: "packet-fixture", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "capture", Path: "/capture", Action: "mock", Status: 200, Body: "captured through raw TCP"}}})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := netplane.ReadCA(db, "w")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.PEM) {
		t.Fatal("CA parse")
	}
	client, packets := clientPackets(t)
	var dialed atomic.Int64
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: ProxyConnector(session.Address, func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != session.Address {
			return nil, errors.New("outside owned loopback proxy")
		}
		dialed.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}), DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event Event) error {
		raw, _ := json.Marshal(event)
		t.Logf("native transport fact: %s", raw)
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := tunnel.Wait(cleanup); err != nil {
			t.Error(err)
		}
	})
	requestBody := []byte{0, 255, 1, 2}
	for _, port := range []uint16{31480, 31443, 31445} {
		t.Logf("raw TCP phase: port=%d dial", port)
		conn, err := gonet.DialContextTCP(t.Context(), client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: port}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		var peer net.Conn = conn
		if port != 31480 {
			tlsConfig := &tls.Config{RootCAs: roots, ServerName: "payload.fixture.invalid", MinVersion: tls.VersionTLS12}
			if port == 31445 {
				tlsConfig.NextProtos = []string{"h2"}
			}
			secure := tls.Client(conn, tlsConfig)
			if err := secure.HandshakeContext(t.Context()); err != nil {
				t.Fatalf("port=%d TLS handshake: %v", port, err)
			}
			peer = secure
		}
		request, err := http.NewRequest("POST", "http://payload.fixture.invalid/capture", bytes.NewReader(requestBody))
		if err != nil {
			t.Fatalf("port=%d construct HTTP request: %v", port, err)
		}
		request.Close = true
		request.Header.Set("Content-Type", "application/octet-stream")
		var response *http.Response
		if port == 31445 {
			secure := peer.(*tls.Conn)
			if secure.ConnectionState().NegotiatedProtocol != "h2" {
				t.Fatal("HTTP/2 was not negotiated")
			}
			cc, connectErr := (&http2.Transport{}).NewClientConn(peer)
			if connectErr != nil {
				t.Fatal(connectErr)
			}
			request.URL.Scheme = "https"
			response, err = cc.RoundTrip(request)
		} else {
			if err := request.Write(peer); err != nil {
				t.Fatal(err)
			}
			response, err = http.ReadResponse(bufio.NewReader(peer), request)
		}
		if err != nil {
			t.Fatalf("port=%d HTTP response headers: %v", port, err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		peer.Close()
		if err != nil || response.StatusCode != 200 || string(body) != "captured through raw TCP" {
			t.Fatalf("port=%d HTTP response body: response=%+v body=%q err=%v", port, response, body, err)
		}
	}
	for {
		wake := db.Wake()
		rows, err := db.List(t.Context(), "flow", "w")
		if err != nil {
			t.Fatal(err)
		}
		closed := 0
		for _, raw := range rows {
			var flow contracts.Flow
			if err := json.Unmarshal(raw, &flow); err != nil {
				t.Fatal(err)
			}
			if flow.Lifecycle != "closed" {
				continue
			}
			if flow.Incomplete || !flow.RequestComplete || flow.RequestHash != digest.Hash(requestBody) || flow.DeliveredResponseBodyRef == "" || flow.ExchangeRef == "" {
				t.Fatal("raw packet request lost real evidence", flow)
			}
			if flow.TransportFacts == nil || flow.TransportFacts.OriginalDestination == "" {
				t.Fatal("no original transport receipt", flow)
			}
			if flow.TransportFacts.OriginalDestination != "198.18.0.2:31480" && flow.TransportFacts.OriginalDestination != "198.18.0.2:31443" && flow.TransportFacts.OriginalDestination != "198.18.0.2:31445" {
				t.Fatal("payload Host replaced original target", flow.TransportFacts)
			}
			if flow.TransportFacts.OriginalDestination != "198.18.0.2:31480" && flow.TransportFacts.ServerName != "payload.fixture.invalid" {
				t.Fatal("actual TLS SNI missing", flow.TransportFacts)
			}
			closed++
		}
		if closed == 3 {
			break
		}
		select {
		case <-wake:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	if packets.syn.Load() < 3 || packets.synack.Load() < 3 || packets.frames.Load() < 12 || dialed.Load() != 3 {
		t.Fatal("did not traverse real TCP handshake and owned proxy", packets.syn.Load(), packets.synack.Load(), packets.frames.Load(), dialed.Load())
	}
	tunnel.Stop()
	if err := tunnel.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRawTCPHalfClosePreservesResponseThroughActualProxyCarrier(t *testing.T) {
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	response := bytes.Repeat([]byte("response after request FIN\n"), 4096)
	request := []byte("SSH-fixture-request-needs-half-close\n")
	served := make(chan error, 1)
	go func() {
		conn, err := proxy.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		connect, err := http.ReadRequest(reader)
		if err != nil {
			served <- err
			return
		}
		if connect.Method != "CONNECT" || connect.Host != "198.18.0.2:31444" || connect.Header.Get(TunnelProtocolHeader) != "opaque" {
			served <- errors.New("original target or opaque protocol changed")
			return
		}
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n"+TunnelProtocolHeader+": opaque\r\n\r\n"); err != nil {
			served <- err
			return
		}
		body, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(body, request) {
			served <- errors.Join(errors.New("request before FIN changed"), err)
			return
		}
		_, err = conn.Write(response)
		if err == nil {
			err = conn.(*net.TCPConn).CloseWrite()
		}
		served <- err
	}()
	client, packets := clientPackets(t)
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: ProxyConnector(proxy.Addr().String(), (&net.Dialer{}).DialContext), DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event Event) error { t.Logf("native transport fact: %+v", event); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Second)
		defer cancel()
		if err := tunnel.Wait(ctx); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 31444}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write(request); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(conn)
	if err != nil || !bytes.Equal(body, response) {
		t.Fatalf("half-closed request lost response: received=%d want=%d error=%v", len(body), len(response), err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestRawTCPResponseFINStillAllowsClientTrailingRequest(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	prefix, tail, reply := []byte("SSH-first-request\n"), []byte("request after response FIN\n"), []byte("response completed first\n")
	served := make(chan error, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		initial := make([]byte, len(prefix))
		if _, err := io.ReadFull(conn, initial); err != nil || !bytes.Equal(initial, prefix) {
			served <- errors.Join(errors.New("initial request changed"), err)
			return
		}
		if _, err := conn.Write(reply); err != nil {
			served <- err
			return
		}
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			served <- err
			return
		}
		actual, err := io.ReadAll(conn)
		if err != nil || !bytes.Equal(actual, tail) {
			served <- errors.Join(errors.New("response FIN discarded trailing client request"), err)
			return
		}
		served <- nil
	}()
	client, packets := clientPackets(t)
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: func(ctx context.Context, _ TCPDestination) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Addr().String())
	}, DialContext: (&net.Dialer{}).DialContext})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		if err := tunnel.Wait(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	conn, err := gonet.DialContextTCP(t.Context(), client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 31444}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write(prefix); err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(conn)
	if err != nil || !bytes.Equal(actual, reply) {
		t.Fatal("response before FIN changed", string(actual), err)
	}
	if _, err := conn.Write(tail); err != nil {
		t.Fatal("remote EOF closed client write side", err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestRawTCPUnsupportedHalfCloseFailsAndPreservesUnknownCarrierClose(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	served := make(chan error, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(io.Discard, conn)
		served <- err
	}()
	var carrier *failedCloseCarrier
	client, packets := clientPackets(t)
	failure := make(chan Event, 1)
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: func(ctx context.Context, _ TCPDestination) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Addr().String())
		if err != nil {
			return nil, err
		}
		carrier = &failedCloseCarrier{Conn: conn}
		return &carrierConn{Conn: carrier}, nil
	}, DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event Event) error {
		if event.Kind == "tcp_failed" {
			failure <- event
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tunnel.Stop() })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 31444}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("SSH-unsupported-half-close\n")); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-failure:
		if !strings.Contains(event.Error, "TCP_HALF_CLOSE_UNSUPPORTED") {
			t.Fatal("unsupported half-close hidden", event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tunnel.Stop()
	if err := tunnel.Wait(ctx); err == nil || !strings.Contains(err.Error(), "fixture close outcome unknown") || !tunnel.Retired() {
		t.Fatal("unknown carrier Close was swallowed", err)
	}
	if carrier == nil || carrier.calls.Load() != 1 {
		t.Fatal("carrier close retried", carrier)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

type closeWriteFixtureConn struct {
	net.Conn
	shutdown func() error
}

func (c *closeWriteFixtureConn) CloseWrite() error { return c.shutdown() }

type afterShutdownReader struct{ ready <-chan struct{} }

func (r afterShutdownReader) Read([]byte) (int, error) { <-r.ready; return 0, io.ErrUnexpectedEOF }

func TestTCPReadFailureCannotNormalizeDisconnectedShutdownAsDoubleEOF(t *testing.T) {
	device, app := net.Pipe()
	remote, host := net.Pipe()
	defer app.Close()
	defer host.Close()
	shutdown := make(chan struct{})
	carrier := &closeWriteFixtureConn{Conn: remote, shutdown: func() error { close(shutdown); return syscall.ENOTCONN }}
	tunnel := &Tunnel{ctx: context.Background()}
	err := tunnel.pump(device, bytes.NewReader(nil), carrier, afterShutdownReader{ready: shutdown})
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, syscall.ENOTCONN) {
		t.Fatal("one read failure was relabeled as natural bidirectional EOF", err)
	}
}

func TestRawTCPHalfClosedPendingResponseCancellationJoinsBothProducers(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	requestDone, release, served := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	defer close(release)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(io.Discard, conn)
		if err != nil {
			served <- err
			return
		}
		close(requestDone)
		<-release // A live peer that intentionally has not replied yet.
		served <- nil
	}()
	client, packets := clientPackets(t)
	var carrier net.Conn
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: func(ctx context.Context, _ TCPDestination) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Addr().String())
		if err != nil {
			return nil, err
		}
		carrier = conn
		return &carrierConn{Conn: conn}, nil
	}, DialContext: (&net.Dialer{}).DialContext})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tunnel.Stop() })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 31444}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("SSH-request-completed\n")); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requestDone:
	case err := <-served:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tunnel.Stop()
	if err := tunnel.Wait(ctx); err != nil || !tunnel.Retired() {
		t.Fatal("half-closed relay survived cancellation", err)
	}
	if n, err := carrier.Read(make([]byte, 1)); n != 0 || !errors.Is(err, net.ErrClosed) {
		t.Fatal("protected host socket remained open after retirement", n, err)
	}
}

func TestRawUDPDNSAndQUICPolicyUseProtectedDialer(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		raw := make([]byte, 65535)
		n, peer, err := server.ReadFrom(raw)
		if err == nil {
			var request dnsmessage.Message
			err = request.Unpack(raw[:n])
			if err == nil {
				request.Response = true
				var response []byte
				response, err = request.Pack()
				if err == nil {
					_, err = server.WriteTo(response, peer)
				}
			}
		}
		served <- err
	}()
	t.Cleanup(func() { server.Close() })
	client, packets := clientPackets(t)
	blocked := make(chan uint16, 1)
	var dnsDials atomic.Int64
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: func(context.Context, TCPDestination) (net.Conn, error) {
		return nil, errors.New("no TCP in DNS fixture")
	}, DNSAddress: server.LocalAddr().String(), OnEvent: func(event Event) error {
		if event.Kind == "udp443_blocked" {
			blocked <- 443
		}
		return nil
	}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "udp" || address != server.LocalAddr().String() {
			return nil, errors.New("unexpected external dispatch")
		}
		dnsDials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tunnel.Stop()
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := tunnel.Wait(cleanup); err != nil {
			t.Error(err)
		}
	})
	dns, err := gonet.DialUDP(client, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 53}), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	question := dnsmessage.Message{Header: dnsmessage.Header{ID: 42, RecursionDesired: true}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("capture.invalid."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	raw, err := question.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dns.Write(raw); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 65535)
	count, err := dns.Read(response)
	if err != nil {
		t.Fatal(err)
	}
	var answer dnsmessage.Message
	if err := answer.Unpack(response[:count]); err != nil || answer.ID != 42 || !answer.Response {
		t.Fatal(answer, err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	quic, err := gonet.DialUDP(client, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 18, 0, 2}), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer quic.Close()
	if _, err := quic.Write([]byte{0xc0, 0, 0, 0, 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case port := <-blocked:
		if port != 443 {
			t.Fatal(port)
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if dnsDials.Load() != 1 {
		t.Fatal("QUIC escaped protected DNS transport", dnsDials.Load())
	}
	tunnel.Stop()
	if err := tunnel.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}
