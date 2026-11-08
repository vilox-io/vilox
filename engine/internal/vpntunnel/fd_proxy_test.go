package vpntunnel

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/vpntunnel/testfixture"
	"golang.org/x/sys/unix"
)

func TestProtectedDialerRejectsHostnameAndUnprotectedSocketBeforeDispatch(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	rejected := errors.New("fixture protect rejected")
	var protects atomic.Int64
	dial := ProtectedDialer(func(fd int) error {
		if _, err := unix.Getpeername(fd); !errors.Is(err, unix.ENOTCONN) {
			t.Errorf("protect after connect: %v", err)
		}
		protects.Add(1)
		return rejected
	})
	if _, err := dial(t.Context(), "tcp", "hostname.invalid:80"); err == nil || protects.Load() != 0 {
		t.Fatal("hostname reached socket creation", err)
	}
	if _, err := dial(t.Context(), "tcp", listener.Addr().String()); !errors.Is(err, rejected) || protects.Load() != 1 {
		t.Fatal(err, protects.Load())
	}
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := listener.Accept(); err == nil {
		conn.Close()
		t.Fatal("rejected socket connected")
	} else if !err.(net.Error).Timeout() {
		t.Fatal(err)
	}
}

func TestAdoptFDStopWaitClosesExactEndpoint(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	tunnel, closed, err := AdoptFD(t.Context(), pair[0], Config{OpenTCP: func(context.Context, TCPDestination) (net.Conn, error) { return nil, errors.New("unused") }, DialContext: (&net.Dialer{}).DialContext})
	if err != nil || closed {
		t.Fatal(closed, err)
	}
	if tunnel.Retired() {
		t.Fatal("live packet reader retired")
	}
	tunnel.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := tunnel.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if !tunnel.Retired() || tunnel.CloseError() != nil {
		t.Fatal("no actual retirement", tunnel.CloseError())
	}
	if _, err := unix.Write(pair[1], []byte{1}); err == nil {
		t.Fatal("retired packet endpoint remained open")
	}
}

func TestAdoptFDValidationFailureStillClosesOwnedEndpoint(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	tunnel, closed, err := AdoptFD(t.Context(), pair[0], Config{})
	if tunnel != nil || !closed || err == nil {
		t.Fatal(tunnel, closed, err)
	}
	if _, err := unix.Write(pair[1], []byte{1}); err == nil {
		t.Fatal("rejected endpoint remained open")
	}
}

func TestTUNReadFailureRetiresEveryProducerAndPublishesFailure(t *testing.T) {
	_, packets := testfixture.ClientPackets(t)
	facts := make(chan Event, 1)
	tunnel, err := New(t.Context(), packets, Config{OpenTCP: func(context.Context, TCPDestination) (net.Conn, error) { return nil, errors.New("unused") }, DialContext: (&net.Dialer{}).DialContext, OnEvent: func(event Event) error { facts <- event; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	packets.Close() // Actual device EOF, without requesting Tunnel.Stop.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := tunnel.Wait(ctx); err == nil || !strings.Contains(err.Error(), "TUN_READ_FAILED") {
		t.Fatal(err)
	}
	if !tunnel.Retired() {
		t.Fatal("TUN failure kept producers alive")
	}
	select {
	case event := <-facts:
		if event.Kind != "tun_io_failed" {
			t.Fatal(event)
		}
	default:
		t.Fatal("packet I/O failure fact missing")
	}
}

func TestProxyConnectorRequiresExactEchoAndPreservesLiteralOriginalTarget(t *testing.T) {
	for _, echo := range []string{"", "Vilox-Tunnel-Protocol: http\r\n", "Vilox-Tunnel-Protocol: tls\r\nVilox-Tunnel-Protocol: tls\r\n", "Vilox-Tunnel-Protocol: tls\r\n"} {
		t.Run(strings.ReplaceAll(echo, "\r\n", "/"), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			served := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					served <- err
					return
				}
				defer conn.Close()
				reader := bufio.NewReader(conn)
				request, err := http.ReadRequest(reader)
				if err == nil && (request.Method != "CONNECT" || request.Host != "[2001:db8::7]:31443" || request.Header.Get(TunnelProtocolHeader) != "tls") {
					err = errors.New("original IP or protocol changed")
				}
				if err == nil {
					_, err = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n"+echo+"\r\nprefetched")
				}
				served <- err
			}()
			stream, err := ProxyConnector(listener.Addr().String(), (&net.Dialer{}).DialContext)(t.Context(), TCPDestination{OriginalDestination: "[2001:db8::7]:31443", Protocol: "tls", ServerName: "not-the-dial-target.invalid"})
			valid := echo == "Vilox-Tunnel-Protocol: tls\r\n"
			if valid {
				if err != nil {
					t.Fatal(err)
				}
				raw, readErr := io.ReadAll(stream)
				stream.Close()
				if readErr != nil || string(raw) != "prefetched" {
					t.Fatal(string(raw), readErr)
				}
			} else if err == nil {
				stream.Close()
				t.Fatal("unconfirmed proxy accepted")
			}
			if err := <-served; err != nil {
				t.Fatal(err)
			}
		})
	}
	var calls int
	connector := ProxyConnector("127.0.0.1:1234", func(context.Context, string, string) (net.Conn, error) { calls++; return nil, errors.New("unexpected") })
	if _, err := connector(t.Context(), TCPDestination{OriginalDestination: "hostname.invalid:443", Protocol: "tls"}); err == nil || calls != 0 {
		t.Fatal("nonliteral original dispatched", calls, err)
	}
}

type failedCloseCarrier struct {
	net.Conn
	calls atomic.Int64
}

func (c *failedCloseCarrier) Close() error {
	c.calls.Add(1)
	return errors.Join(c.Conn.Close(), errors.New("fixture close outcome unknown"))
}

func TestCancelledCONNECTRetainsFirstUnknownCloseWithoutRetry(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{})
	serverClosed := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverClosed <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		_, err = http.ReadRequest(reader)
		if err == nil {
			close(accepted)
			_, err = reader.ReadByte()
			if errors.Is(err, io.EOF) {
				err = nil
			}
		}
		serverClosed <- err
	}()
	var carrier *failedCloseCarrier
	connector := ProxyConnector(listener.Addr().String(), func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		carrier = &failedCloseCarrier{Conn: conn}
		return carrier, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := connector(ctx, TCPDestination{OriginalDestination: "198.18.0.2:31234", Protocol: "tls"})
		result <- err
	}()
	select {
	case <-accepted:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	cancel()
	err = <-result
	var retirement *carrierRetirementError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &retirement) || !strings.Contains(err.Error(), "fixture close outcome unknown") {
		t.Fatal(err)
	}
	if carrier.calls.Load() != 1 {
		t.Fatal("unknown close retried", carrier.calls.Load())
	}
	if err := <-serverClosed; err != nil {
		t.Fatal(err)
	}
}
