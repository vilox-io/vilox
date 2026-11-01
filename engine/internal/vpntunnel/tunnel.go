// Package vpntunnel owns packet transport and its confirmed retirement. Native
// consent, UID selection and the protected socket callback belong to Android.
package vpntunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"

	"github.com/xjasonlyu/tun2socks/v2/core"
	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"github.com/xjasonlyu/tun2socks/v2/core/device/iobased"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

type Config struct {
	// OpenTCP receives the original IP destination separately from observed
	// Host/SNI. Its returned stream must preserve that destination and support
	// CloseWrite() error, retaining TCP half-close through any carrier wrapper.
	OpenTCP func(context.Context, TCPDestination) (net.Conn, error)
	// Every socket, including DNS and the carrier, must use the protected dialer.
	DialContext func(context.Context, string, string) (net.Conn, error)
	DNSAddress  string
	OnEvent     func(Event) error
}

type Tunnel struct {
	ctx         context.Context
	cancel      context.CancelFunc
	config      Config
	packets     io.ReadWriteCloser
	link        *iobased.Endpoint
	stack       *stack.Stack
	mu          sync.Mutex
	closed      bool
	connections map[net.Conn]bool
	errors      []error
	closeErrors []error
	wg          sync.WaitGroup
	once        sync.Once
	done        chan struct{}
	ready       chan struct{}
}

// New adopts packets after successful construction. Stop closes that exact
// packet source and every admitted transport; Wait confirms all producers exit.
func New(ctx context.Context, packets io.ReadWriteCloser, config Config) (*Tunnel, error) {
	if config.DialContext == nil || config.OpenTCP == nil {
		return nil, errors.New("protected dialer required")
	}
	observed := &packetIO{ReadWriteCloser: packets, failed: make(chan error, 1)}
	link, err := iobased.New(observed, 1500, 0)
	if err != nil {
		return nil, err
	}
	tunnelCtx, cancel := context.WithCancel(ctx)
	t := &Tunnel{ctx: tunnelCtx, cancel: cancel, config: config, packets: packets, link: link, connections: map[net.Conn]bool{}, done: make(chan struct{}), ready: make(chan struct{})}
	t.stack, err = core.CreateStack(&core.Config{LinkEndpoint: link, TransportHandler: t})
	if err != nil {
		cancel()
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		close(t.ready)
		return nil, err
	}
	close(t.ready)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		select {
		case err := <-observed.failed:
			if tunnelCtx.Err() == nil {
				t.mu.Lock()
				t.errors = append(t.errors, err)
				t.mu.Unlock()
				_ = t.publish(Event{Kind: "tun_io_failed", Error: err.Error()})
			}
		case <-tunnelCtx.Done():
		}
		t.Stop()
	}()
	return t, nil
}

func (t *Tunnel) admit(conn net.Conn) bool {
	<-t.ready // packet dispatch may start while CreateStack is still configuring.
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.closeErrors = append(t.closeErrors, err)
		}
		return false
	}
	t.connections[conn] = true
	t.wg.Add(1)
	return true
}
func (t *Tunnel) finish(conn net.Conn, err error) {
	closeErr := conn.Close()
	t.mu.Lock()
	delete(t.connections, conn)
	if err != nil && t.ctx.Err() == nil {
		t.errors = append(t.errors, err)
	}
	if closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
		t.closeErrors = append(t.closeErrors, closeErr)
	}
	t.mu.Unlock()
	t.wg.Done()
}

func (t *Tunnel) closeTransport(conn io.Closer) {
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.mu.Lock()
		t.closeErrors = append(t.closeErrors, err)
		t.mu.Unlock()
	}
}

func (t *Tunnel) closeOnCancel(transports ...io.Closer) func() {
	retired := make(chan struct{})
	stop := context.AfterFunc(t.ctx, func() {
		defer close(retired)
		for _, transport := range transports {
			t.closeTransport(transport)
		}
	})
	return func() {
		if !stop() {
			<-retired
		}
	}
}

func (t *Tunnel) HandleTCP(conn adapter.TCPConn) {
	if !t.admit(conn) {
		return
	}
	go func() {
		destination, prefix, err := inspectTCP(t.ctx, conn)
		if err == nil {
			err = t.publish(Event{Kind: "tcp_observed", Destination: destination})
		}
		if err == nil {
			var remote net.Conn
			remote, err = t.config.OpenTCP(t.ctx, destination)
			if err == nil {
				err = t.pump(conn, prefix, remote, remote)
			}
		}
		var retirement *carrierRetirementError
		if errors.As(err, &retirement) {
			t.mu.Lock()
			t.closeErrors = append(t.closeErrors, retirement)
			t.mu.Unlock()
		}
		if err != nil && t.ctx.Err() == nil {
			err = errors.Join(err, t.publish(Event{Kind: "tcp_failed", Destination: destination, Error: err.Error()}))
		}
		t.finish(conn, err)
	}()
}

func (t *Tunnel) pump(device net.Conn, deviceReader io.Reader, remote net.Conn, remoteReader io.Reader) error {
	retireCancellation := t.closeOnCancel(remote, device)
	defer retireCancellation()
	type relayResult struct {
		copyErr, shutdownErr error
	}
	results := make(chan relayResult, 2)
	relay := func(destination net.Conn, source io.Reader) {
		var result relayResult
		_, result.copyErr = io.Copy(destination, source)
		if result.copyErr == nil {
			// EOF retires only this direction. Full close can discard the
			// peer's queued response (and makes gonet RST unread TCP data).
			result.shutdownErr = closeTCPWrite(destination)
		}
		results <- result
	}
	go relay(remote, deviceReader)
	go relay(device, remoteReader)
	first := <-results
	if first.copyErr != nil || first.shutdownErr != nil && !errors.Is(first.shutdownErr, syscall.ENOTCONN) {
		// A real read/write/half-close failure cannot leave its opposite
		// producer waiting forever. Cancellation follows the same full-close
		// path through closeOnCancel and retains original Close errors.
		t.closeTransport(remote)
		t.closeTransport(device)
	}
	second := <-results
	t.closeTransport(remote)
	t.closeTransport(device)
	// A peer may finish both TCP FINs before the final shutdownWrite reaches
	// its kernel socket. Accept ENOTCONN only with EOF from both copies; it is
	// never permission to hide a read/write failure or an unknown Close.
	if first.copyErr == nil && second.copyErr == nil {
		if errors.Is(first.shutdownErr, syscall.ENOTCONN) {
			first.shutdownErr = nil
		}
		if errors.Is(second.shutdownErr, syscall.ENOTCONN) {
			second.shutdownErr = nil
		}
	}
	return errors.Join(first.copyErr, first.shutdownErr, second.copyErr, second.shutdownErr)
}

func (t *Tunnel) HandleUDP(conn adapter.UDPConn) {
	if !t.admit(conn) {
		return
	}
	go func() {
		id := conn.ID()
		port := id.LocalPort
		destination := TCPDestination{Source: net.JoinHostPort(id.RemoteAddress.String(), strconv.Itoa(int(id.RemotePort))), OriginalDestination: net.JoinHostPort(id.LocalAddress.String(), strconv.Itoa(int(port))), Protocol: "udp"}
		if port == 443 {
			err := t.publish(Event{Kind: "udp443_blocked", Destination: destination})
			t.finish(conn, err)
			return
		}
		if port != 53 || t.config.DNSAddress == "" {
			err := errors.New("UDP_PROTOCOL_UNSUPPORTED")
			t.finish(conn, errors.Join(err, t.publish(Event{Kind: "udp_unsupported", Destination: destination, Error: err.Error()})))
			return
		}
		remote, err := t.config.DialContext(t.ctx, "udp", t.config.DNSAddress)
		if err == nil {
			err = t.publish(Event{Kind: "udp_dns_opened", Destination: destination, ActualDestination: t.config.DNSAddress})
			if err == nil {
				err = t.pumpDatagrams(conn, remote)
			}
			t.closeTransport(remote)
		}
		if err != nil && t.ctx.Err() == nil {
			err = errors.Join(err, t.publish(Event{Kind: "udp_failed", Destination: destination, Error: err.Error()}))
		}
		t.finish(conn, err)
	}()
}

func (t *Tunnel) pumpDatagrams(device, remote net.Conn) error {
	retireCancellation := t.closeOnCancel(remote, device)
	defer retireCancellation()
	copyDatagrams := func(out io.Writer, in io.Reader) error {
		packet := make([]byte, 65535)
		for {
			n, err := in.Read(packet)
			if err != nil {
				return err
			}
			written, err := out.Write(packet[:n])
			if err != nil {
				return err
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
	}
	results := make(chan error, 2)
	go func() { results <- copyDatagrams(remote, device) }()
	go func() { results <- copyDatagrams(device, remote) }()
	first := <-results
	t.closeTransport(remote)
	t.closeTransport(device)
	second := <-results
	if errors.Is(first, net.ErrClosed) {
		first = nil
	}
	if errors.Is(second, net.ErrClosed) {
		second = nil
	}
	return errors.Join(first, second)
}

func (t *Tunnel) Stop() {
	t.once.Do(func() {
		t.cancel()
		t.mu.Lock()
		t.closed = true
		connections := make([]net.Conn, 0, len(t.connections))
		for conn := range t.connections {
			connections = append(connections, conn)
		}
		t.mu.Unlock()
		for _, conn := range connections {
			t.closeTransport(conn)
		}
		t.closeTransport(t.packets)
		t.link.Close()
		t.stack.Close()
		go func() { t.wg.Wait(); t.link.Wait(); t.stack.Wait(); close(t.done) }()
	})
}

func (t *Tunnel) Wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return errors.Join(errors.Join(t.errors...), errors.Join(t.closeErrors...))
}

func (t *Tunnel) CloseError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return errors.Join(t.closeErrors...)
}
