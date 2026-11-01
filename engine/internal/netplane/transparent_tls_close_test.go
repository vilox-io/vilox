package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/sys/unix"
)

type tlsSocketCloseReceipt struct {
	pending  int
	peekErr  error
	closeErr error
}

// The TLS 1.2 alert record header identifies the server's close_notify without
// interpreting encrypted payload. Hold only full Close so the peer can put its
// reciprocal close_notify and FIN on this actual TCP socket first.
type observedTLSCloseSocket struct {
	*net.TCPConn
	notifyWritten chan struct{}
	allowClose    <-chan struct{}
	receipt       chan<- tlsSocketCloseReceipt
	alertOnce     sync.Once
	closeOnce     sync.Once
	closeErr      error
}

func (c *observedTLSCloseSocket) Write(raw []byte) (int, error) {
	n, err := c.TCPConn.Write(raw)
	if err == nil && n >= 5 && raw[0] == 21 {
		c.alertOnce.Do(func() { close(c.notifyWritten) })
	}
	return n, err
}

func (c *observedTLSCloseSocket) CloseWrite() error {
	err := c.TCPConn.CloseWrite()
	if err == nil {
		c.alertOnce.Do(func() { close(c.notifyWritten) })
	}
	return err
}

func (c *observedTLSCloseSocket) Close() error {
	c.closeOnce.Do(func() {
		<-c.allowClose
		var receipt tlsSocketCloseReceipt
		raw, err := c.TCPConn.SyscallConn()
		if err == nil {
			err = raw.Read(func(fd uintptr) bool {
				var b [128]byte
				receipt.pending, _, receipt.peekErr = unix.Recvfrom(int(fd), b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
				return !errors.Is(receipt.peekErr, unix.EAGAIN) && !errors.Is(receipt.peekErr, unix.EWOULDBLOCK)
			})
		}
		if err != nil {
			receipt.peekErr = err
		}
		c.closeErr = c.TCPConn.Close()
		receipt.closeErr = c.closeErr
		c.receipt <- receipt
	})
	return c.closeErr
}

func TestTunnelHTTPConnectionCloseDrainsReciprocalTLSNotifyBeforeSocketClose(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(tls.VersionName(version), func(t *testing.T) {
			testTunnelHTTPConnectionCloseDrainsReciprocalTLSNotifyBeforeSocketClose(t, version)
		})
	}
}

func testTunnelHTTPConnectionCloseDrainsReciprocalTLSNotifyBeforeSocketClose(t *testing.T, version uint16) {
	n := setupNet(t)
	ca, err := EnsureCA(n.DB, "w")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Leaf("retirement.transparent.invalid")
	if err != nil {
		t.Fatal(err)
	}
	clientRaw, serverRaw := transparentSocketPair(t)
	if err := clientRaw.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := serverRaw.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	allowClose := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(allowClose) }) }
	defer release()
	receipts := make(chan tlsSocketCloseReceipt, 1)
	observed := &observedTLSCloseSocket{TCPConn: serverRaw.(*net.TCPConn), notifyWritten: make(chan struct{}), allowClose: allowClose, receipt: receipts}
	serverTLS := tls.Server(observed, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: version, MaxVersion: version})
	served := make(chan tunnelHTTPRetirement, 1)
	go func() {
		served <- n.serveTunnelHTTP(&boundConn{}, t.Context(), serverTLS, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "complete response before retirement")
		}), false)
	}()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	clientTLS := tls.Client(clientRaw, &tls.Config{RootCAs: roots, ServerName: "retirement.transparent.invalid", MinVersion: version, MaxVersion: version})
	request, err := http.NewRequest("GET", "https://retirement.transparent.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Close = true
	if err := request.Write(clientTLS); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(clientTLS), request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "complete response before retirement" {
		t.Fatal("HTTP response changed before retirement", string(body), err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-observed.notifyWritten:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if err := clientTLS.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if err := clientRaw.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	release()
	receipt := <-receipts
	t.Logf("owned HTTP/TLS full-close receipt: unreadSocketBytes=%d peekError=%v closeError=%v", receipt.pending, receipt.peekErr, receipt.closeErr)
	if _, err := clientTLS.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("server TLS close_notify missing", err)
	}
	_, rawErr := clientRaw.Read(make([]byte, 1))
	retirement := <-served
	if retirement.drainErr != nil || retirement.actualCloseErr != nil {
		t.Fatal("clean TLS retirement reported failure", retirement)
	}
	if receipt.peekErr != nil || receipt.closeErr != nil || receipt.pending != 0 || !errors.Is(rawErr, io.EOF) {
		t.Fatalf("HTTP success did not prove clean TCP retirement: pending=%d peek=%v close=%v peerRead=%v", receipt.pending, receipt.peekErr, receipt.closeErr, rawErr)
	}
}

type retirementCloseReceiptConn struct {
	net.Conn
	calls   atomic.Int64
	failure error
}

func (c *retirementCloseReceiptConn) Close() error {
	c.calls.Add(1)
	return errors.Join(c.Conn.Close(), c.failure)
}

func (c *retirementCloseReceiptConn) CloseWrite() error {
	writer, err := tunnelHTTPWriteCloser(c.Conn)
	if err != nil {
		return err
	}
	return writer.CloseWrite()
}

func TestTunnelHTTPCancelledDrainPreservesCloseFailureWithoutRepeatingClose(t *testing.T) {
	client, server := transparentSocketPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unknown := errors.New("fixture physical Close outcome unknown")
	physical := &retirementCloseReceiptConn{Conn: server, failure: unknown}
	retiring := newRetiringTunnelHTTPConn(ctx, physical)
	closed := make(chan error, 1)
	go func() { closed <- retiring.Close() }()
	if _, err := io.ReadAll(client); err != nil {
		t.Fatal("write half-close did not reach actual peer", err)
	}
	cancel()
	if err := <-closed; !errors.Is(err, context.Canceled) || !errors.Is(err, unknown) {
		t.Fatal("cancellation or actual Close failure lost", err)
	}
	retirement := retiring.retirement()
	if !errors.Is(retirement.drainErr, context.Canceled) || !errors.Is(retirement.actualCloseErr, unknown) {
		t.Fatal("drain and actual socket Close were conflated", retirement)
	}
	if err := retiring.Close(); !errors.Is(err, unknown) || physical.calls.Load() != 1 {
		t.Fatal("repeated Close changed or repeated original outcome", err, physical.calls.Load())
	}
}

func TestTunnelHTTPDrainKeepsPeerResetSeparateFromSuccessfulPhysicalClose(t *testing.T) {
	client, server := transparentSocketPair(t)
	retiring := newRetiringTunnelHTTPConn(t.Context(), server)
	closed := make(chan error, 1)
	go func() { closed <- retiring.Close() }()
	if _, err := io.ReadAll(client); err != nil {
		t.Fatal("server FIN missing before peer reset", err)
	}
	if err := client.(*net.TCPConn).SetLinger(0); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("pending transport bytes")); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-closed; !errors.Is(err, syscall.ECONNRESET) {
		t.Fatal("peer TCP reset was hidden", err)
	}
	retirement := retiring.retirement()
	if retirement.actualCloseErr != nil || !errors.Is(retirement.drainErr, syscall.ECONNRESET) {
		t.Fatal("peer reset incorrectly became unknown physical Close", retirement)
	}
}

func TestTunnelHTTP2RetirementJoinsFrameReaderBeforeDrainingTLS(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(tls.VersionName(version), func(t *testing.T) {
			n := setupNet(t)
			ca, err := EnsureCA(n.DB, "w")
			if err != nil {
				t.Fatal(err)
			}
			cert, err := ca.Leaf("h2-retirement.transparent.invalid")
			if err != nil {
				t.Fatal(err)
			}
			clientRaw, serverRaw := transparentSocketPair(t)
			if err := clientRaw.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			allow := make(chan struct{})
			close(allow)
			receipts := make(chan tlsSocketCloseReceipt, 1)
			observed := &observedTLSCloseSocket{TCPConn: serverRaw.(*net.TCPConn), notifyWritten: make(chan struct{}), allowClose: allow, receipt: receipts}
			serverTLS := tls.Server(observed, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: version, MaxVersion: version, NextProtos: []string{"h2"}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			bound := &boundConn{}
			served := make(chan tunnelHTTPRetirement, 1)
			go func() {
				if err := serverTLS.HandshakeContext(ctx); err != nil {
					served <- tunnelHTTPRetirement{drainErr: err}
					return
				}
				served <- n.serveTunnelHTTP(bound, ctx, serverTLS, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "h2 response before GOAWAY")
				}), true)
			}()
			roots := x509.NewCertPool()
			roots.AddCert(ca.Cert)
			clientTLS := tls.Client(clientRaw, &tls.Config{RootCAs: roots, ServerName: "h2-retirement.transparent.invalid", MinVersion: version, MaxVersion: version, NextProtos: []string{"h2"}})
			if err := clientTLS.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			cc, err := (&http2.Transport{}).NewClientConn(clientTLS)
			if err != nil {
				t.Fatal(err)
			}
			defer cc.Close()
			request, err := http.NewRequestWithContext(ctx, "GET", "https://h2-retirement.transparent.invalid/", nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := cc.RoundTrip(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			if err != nil || string(body) != "h2 response before GOAWAY" {
				t.Fatal(string(body), err)
			}
			if err := response.Body.Close(); err != nil {
				t.Fatal(err)
			}
			bound.beginDrain(ctx)
			if bound.goAway() == nil {
				t.Fatal("actual configured HTTP/2 shutdown owner missing")
			}
			retirement := <-served
			receipt := <-receipts
			if retirement.drainErr != nil || retirement.actualCloseErr != nil || receipt.pending != 0 || receipt.peekErr != nil || receipt.closeErr != nil {
				t.Fatal("HTTP/2 protocol reader or TLS tail survived retirement", retirement, receipt)
			}
		})
	}
}

func TestTransparentHTTPUnparsedDrainTailPublishesGapWithoutInventingFlow(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "complete response")
	conn := transparentConnect(t, s.Address, "127.0.0.1:1", "http")
	request, err := http.NewRequest("GET", "http://tail.transparent.invalid/home", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Close = true
	if err := request.Write(conn); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "complete response" {
		t.Fatal(string(body), err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatal("server did not half-close before drain", err)
	}
	if _, err := io.WriteString(conn, "unparsed application tail after server FIN"); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*bufferedConn).Conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	gap := transparentEvent(t, n, s.BindingID, "network.capture_gap")
	if gap["reason"] != "transparent_http_capture_incomplete" {
		t.Fatal("unparsed tail was silently counted as complete capture", gap)
	}
	terminal := transparentEvent(t, n, s.BindingID, "network.tunnel_closed")
	if terminal["error"] != "transparent_http_drain_failed" || terminal["producersRetired"] != true || terminal["captureSourceRetired"] != true || terminal["captureSourceId"] != gap["captureSourceId"] {
		t.Fatal("actual retirement and capture completeness were conflated", terminal)
	}
	closed := captureSourceSequence(t, n)
	checkCaptureSourceGap(t, n, s.BindingID, 0, closed, true)
	checkCaptureSourceGap(t, n, s.BindingID, closed, closed, false)
	if flows := transparentFlows(t, n, s.BindingID, 1); len(flows) != 1 {
		t.Fatal("unparsed application bytes invented HTTP flow", flows)
	}
}
