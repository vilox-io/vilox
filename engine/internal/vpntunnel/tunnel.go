// Package vpntunnel owns packet transport and its confirmed retirement. Native
// consent, App selection and protected device sockets belong to the platform.
package vpntunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"syscall"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"github.com/xjasonlyu/tun2socks/v2/core/device/iobased"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

type Config struct {
	// GatewayTCP delegates classification to the authenticated host ingress.
	// Device-native and legacy carriers retain their client-first inspection.
	GatewayTCP bool
	// MTU is the actual remote IP link budget. Zero retains the legacy 1500.
	MTU int

	// OpenTCP receives the original IP destination separately from observed
	// Host/SNI. Its returned stream must preserve that destination and support
	// CloseWrite() error, retaining TCP half-close through any carrier wrapper.
	OpenTCP func(context.Context, TCPDestination) (net.Conn, error)
	// DialContext opens a socket only; application payload IO belongs to Tunnel
	// after it returns. Device sockets, including DNS/carrier, use the protected
	// dialer; host-side carrier sockets are already outside the device VPN.
	DialContext func(context.Context, string, string) (net.Conn, error)
	// VirtualDNSAddresses are the DNS service endpoints advertised by the
	// native VPN owner. Only these addresses use the explicitly selected DNS
	// strategy; no service is installed implicitly when the list is empty.
	VirtualDNSAddresses []netip.Addr
	// DNSAddress selects a direct protected socket resolver. DNSExchange instead
	// delegates original DNS messages to the platform resolver and must be paired
	// with CancelDNS, which fences admission and wakes all pending exchanges.
	// The two strategies are mutually exclusive.
	DNSAddress  string
	DNSExchange func([]byte) ([]byte, error)
	CancelDNS   func() error
	OnEvent     func(Event) error
}

type Tunnel struct {
	ctx              context.Context
	parent           context.Context
	cancel           context.CancelFunc
	config           Config
	packets          *packetIO
	link             *iobased.Endpoint
	stack            *stack.Stack
	mu               sync.Mutex
	closed           bool
	retirementReason retirementReason
	connections      map[net.Conn]*connectionState
	errors           []error
	closeErrors      []error
	wg               sync.WaitGroup
	once             sync.Once
	done             chan struct{}
	ready            chan struct{}
	readyOnce        sync.Once
}

type connectionState struct {
	tcp    *TCPDestination
	client *TCPStreamObserver
	relay  *TCPRelayFacts
}

type retirementReason string

const (
	retirementExternalStop             retirementReason = "external_stop"
	retirementParentCancelled          retirementReason = "parent_cancelled"
	retirementTUNIOFailed              retirementReason = "tun_io_failed"
	retirementEventPublicationFailed   retirementReason = "event_publication_failed"
	retirementConstructionFailed       retirementReason = "construction_failed"
	retirementConnectionIdentityFailed retirementReason = "connection_identity_failed"
)

// ConstructionError records the cleanup performed before New returns an error.
// PacketClosed is independent from the confirmed retirement of every producer.
type ConstructionError struct {
	Cause            error
	PacketClosed     bool
	ProducersRetired bool
}

func (e *ConstructionError) Error() string { return e.Cause.Error() }
func (e *ConstructionError) Unwrap() error { return e.Cause }

// New adopts packets on entry, including failure. The caller must never close
// it again. A construction error is returned only after link/stack producers
// have joined; ConstructionError retains any failure to close the packet source.
func New(ctx context.Context, packets io.ReadWriteCloser, config Config) (*Tunnel, error) {
	if packets == nil {
		return nil, &ConstructionError{Cause: errors.New("packet source required"), ProducersRetired: true}
	}
	// The owner records why retirement starts before propagating cancellation.
	// The one monitor below still propagates the parent's cancellation/deadline.
	tunnelCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t := &Tunnel{ctx: tunnelCtx, parent: ctx, cancel: cancel, config: config, connections: map[net.Conn]*connectionState{}, done: make(chan struct{}), ready: make(chan struct{})}
	observed := &packetIO{ReadWriteCloser: packets, failed: make(chan error, 1), ctx: tunnelCtx, ready: t.ready, observe: t.observePacket}
	t.packets = observed
	if err := ctx.Err(); err != nil {
		return nil, t.constructionFailure(err, retirementParentCancelled)
	}
	if config.DialContext == nil || config.OpenTCP == nil {
		return nil, t.constructionFailure(errors.New("protected dialer required"), retirementConstructionFailed)
	}
	if err := validateDNSService(config); err != nil {
		return nil, t.constructionFailure(err, retirementConstructionFailed)
	}
	mtu := config.MTU
	if mtu == 0 {
		mtu = 1500
	}
	if mtu < 1280 || mtu > 1500 {
		return nil, t.constructionFailure(errors.New("VPN_LINK_MTU_UNSUPPORTED"), retirementConstructionFailed)
	}
	link, err := iobased.New(observed, uint32(mtu), 0)
	if err != nil {
		return nil, t.constructionFailure(err, retirementConstructionFailed)
	}
	t.link = link
	if err = t.configureStack(); err != nil {
		return nil, t.constructionFailure(err, retirementConstructionFailed)
	}
	if err = ctx.Err(); err != nil {
		return nil, t.constructionFailure(err, retirementParentCancelled)
	}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		select {
		case err := <-observed.failed:
			if tunnelCtx.Err() == nil {
				t.mu.Lock()
				t.errors = append(t.errors, err)
				t.recordRetirementLocked(retirementTUNIOFailed)
				t.mu.Unlock()
				t.stop(retirementTUNIOFailed)
				_ = t.publish(Event{Kind: "tun_io_failed", Error: err.Error()})
			}
		case <-ctx.Done():
			t.stop(retirementParentCancelled)
		case <-tunnelCtx.Done():
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, t.constructionFailure(err, retirementParentCancelled)
	}
	t.readyOnce.Do(func() { close(t.ready) })
	return t, nil
}

func (t *Tunnel) constructionFailure(cause error, reason retirementReason) error {
	t.stop(reason)
	retirement := t.Wait(context.Background())
	return &ConstructionError{Cause: errors.Join(cause, retirement), PacketClosed: t.packets.closeErr == nil, ProducersRetired: t.Retired()}
}

func (t *Tunnel) admit(conn net.Conn) bool {
	<-t.ready // Configuration must finish before a transport is admitted.
	t.mu.Lock()
	// Parent cancellation must also fence admission if the monitor has not
	// been scheduled yet. No connection can dispatch through that gap.
	if t.parent.Err() != nil {
		t.recordRetirementLocked(retirementParentCancelled)
	}
	if t.closed {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.closeErrors = append(t.closeErrors, err)
		}
		t.mu.Unlock()
		return false
	}
	t.connections[conn] = &connectionState{}
	t.wg.Add(1)
	t.mu.Unlock()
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
	if original, ok := conn.(net.Conn); ok {
		t.mu.Lock()
		if state := t.connections[original]; state != nil && state.client != nil {
			state.client.BeforeLocalClose()
		}
		t.mu.Unlock()
	}
	var closeErr error
	if udp, ok := conn.(*udpObservedConn); ok {
		t.mu.Lock()
		reason := string(t.retirementReason)
		t.mu.Unlock()
		if reason == "" {
			reason = "relay_peer_finished"
		}
		closeErr = udp.closeWithReason(reason)
	} else {
		closeErr = conn.Close()
	}
	if err := closeErr; err != nil && !errors.Is(err, net.ErrClosed) {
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
		nativeConnectionID, identityErr := newNativeConnectionID()
		if identityErr != nil {
			failure := errors.New("TCP_CONNECTION_ID_UNAVAILABLE")
			t.mu.Lock()
			t.errors = append(t.errors, failure)
			t.mu.Unlock()
			t.stop(retirementConnectionIdentityFailed)
			t.finish(conn, failure)
			return
		}
		id := conn.ID()
		dns := t.isVirtualDNS(id.LocalAddress) && id.LocalPort == 53
		var destination TCPDestination
		var prefix io.Reader
		var err error
		var inspection *TCPInspectionFacts
		var client *TCPStreamObserver
		if dns {
			// DNS over TCP has its own length-prefixed stream. It never
			// enters HTTP/TLS inspection or the transparent HTTP carrier.
			destination, prefix = transportDestination(id, "dns"), conn
		} else {
			client = NewTCPStreamObserver(TCPClientStreamProducer, true)
			t.mu.Lock()
			t.connections[conn].client = client
			if t.closed || t.retirementReason != "" || t.ctx.Err() != nil || t.parent.Err() != nil {
				client.BeforeLocalClose()
			}
			t.mu.Unlock()
			if t.config.GatewayTCP {
				destination, prefix = transportDestination(id, "unclassified"), &observedTCPConn{TCPConn: conn, observer: client}
			} else {
				destination, prefix, err = inspectTCP(t.ctx, &observedTCPConn{TCPConn: conn, observer: client})
			}
		}
		destination.NativeConnectionID = nativeConnectionID
		t.mu.Lock()
		var failedInspection *tcpInspectionError
		if errors.As(err, &failedInspection) {
			facts := failedInspection.facts
			facts.CompletionBeforeRetirement = t.retirementReason == "" && t.ctx.Err() == nil && t.parent.Err() == nil
			inspection = &facts
		}
		t.connections[conn].tcp = &destination
		t.mu.Unlock()
		if err == nil && !dns {
			err = t.publish(Event{Kind: "tcp_observed", Destination: destination, ClientStream: client.Snapshot()})
		}
		if err == nil && dns && t.config.DNSExchange != nil {
			err = t.publish(Event{Kind: "tcp_dns_opened", Destination: destination, PacketSource: PacketIOProducer})
			if err == nil {
				err = t.exchangeDNSTCP(conn)
			}
			t.closeTransport(conn)
			err = errors.Join(err, t.publish(Event{Kind: "tcp_retired", Destination: destination}))
		} else if err == nil {
			var remote net.Conn
			if dns {
				remote, err = t.config.DialContext(t.ctx, "tcp", t.config.DNSAddress)
				if err == nil {
					err = t.publish(Event{Kind: "tcp_dns_opened", Destination: destination, ActualDestination: t.config.DNSAddress})
				}
			} else {
				remote, err = t.config.OpenTCP(t.ctx, destination)
			}
			if err == nil {
				err = t.pump(conn, prefix, remote, remote)
			} else if remote != nil {
				t.closeTransport(remote)
			}
		}
		var retirement *carrierRetirementError
		if errors.As(err, &retirement) {
			t.mu.Lock()
			t.closeErrors = append(t.closeErrors, retirement)
			t.mu.Unlock()
		}
		if err != nil && (t.ctx.Err() == nil || dns && t.config.DNSExchange != nil) {
			event := Event{Kind: "tcp_failed", Destination: destination, Error: err.Error(), TCPInspection: inspection, DNSExchange: dnsFailureFacts(err)}
			var truncated *truncatedCarrierResponse
			event.TruncatedCarrierResponse = errors.As(err, &truncated)
			if client != nil {
				event.ClientStream = client.Snapshot()
				t.mu.Lock()
				event.Relay = t.connections[conn].relay
				t.mu.Unlock()
			}
			publicationErr := t.publish(event)
			if publicationErr == nil && t.config.OnEvent != nil && event.EmptyBeforeApplication() {
				// The event owner accepted the original EOF and connection proof.
				// Repeating it as an unattributed capture error would discard
				// that provenance at the final native receipt. Capture consumers
				// still require the synchronized journal and retained proof.
				err = nil
			} else {
				err = errors.Join(err, publicationErr)
			}
		}
		t.finish(conn, err)
	}()
}

func (t *Tunnel) pump(device net.Conn, deviceReader io.Reader, remote net.Conn, remoteReader io.Reader) error {
	retireCancellation := t.closeOnCancel(remote, device)
	defer retireCancellation()
	type relayResult struct {
		facts                TCPRelayDirectionFacts
		copyErr, shutdownErr error
	}
	results := make(chan relayResult, 2)
	relay := func(direction string, destination net.Conn, source io.Reader) {
		var result relayResult
		result.facts.Direction = direction
		result.facts.Bytes, result.copyErr = io.Copy(destination, source)
		t.mu.Lock()
		result.facts.CopyCompletionBeforeRetirement = t.retirementReason == ""
		t.mu.Unlock()
		result.facts.EOF = result.copyErr == nil
		if result.copyErr == nil {
			// EOF retires only this direction. Full close can discard the
			// peer's queued response (and makes gonet RST unread TCP data).
			result.facts.ShutdownAttempted = true
			result.shutdownErr = closeTCPWrite(destination)
			if result.shutdownErr != nil {
				result.facts.ShutdownError = result.shutdownErr.Error()
			}
		} else {
			result.facts.CopyError = result.copyErr.Error()
		}
		results <- result
	}
	go relay("device_to_carrier", remote, deviceReader)
	go relay("carrier_to_device", device, remoteReader)
	first := <-results
	if first.copyErr != nil || first.shutdownErr != nil && !errors.Is(first.shutdownErr, syscall.ENOTCONN) {
		// A real read/write/half-close failure cannot leave its opposite
		// producer waiting forever. Cancellation follows the same full-close
		// path through closeOnCancel and retains original Close errors.
		t.closeTransport(remote)
		t.closeTransport(device)
	}
	second := <-results
	for _, result := range []*relayResult{&first, &second} {
		switch {
		case !result.facts.ShutdownAttempted:
			result.facts.ShutdownDisposition = "not_attempted"
		case result.shutdownErr == nil:
			result.facts.ShutdownDisposition = "completed"
		case first.copyErr == nil && second.copyErr == nil && errors.Is(result.shutdownErr, syscall.ENOTCONN):
			result.facts.ShutdownDisposition = "peer_already_closed"
		default:
			result.facts.ShutdownDisposition = "failed"
		}
	}
	t.closeTransport(remote)
	t.closeTransport(device)
	// Ownership is the admitted connection object, never an endpoint/time
	// lookup. Stop does not remove it; finish releases it after this event.
	t.mu.Lock()
	state := t.connections[device]
	admittedTCP := state != nil && state.tcp != nil
	var destination TCPDestination
	var client *TCPStreamObserver
	if admittedTCP {
		destination = *state.tcp
		client = state.client
	}
	reason := string(t.retirementReason)
	if reason == "" {
		reason = "none"
	}
	cancelled := t.ctx.Err() != nil
	t.mu.Unlock()
	var publicationErr error
	if admittedTCP {
		facts := TCPRelayFacts{Cancelled: cancelled, RetirementReason: reason}
		for _, result := range [2]relayResult{first, second} {
			if result.facts.Direction == "device_to_carrier" {
				facts.DeviceToCarrier = result.facts
			} else {
				facts.CarrierToDevice = result.facts
			}
		}
		event := Event{Kind: "tcp_retired", Destination: destination, Relay: &facts}
		if client != nil {
			event.ClientStream = client.Snapshot()
		}
		t.mu.Lock()
		state.relay = &facts
		t.mu.Unlock()
		publicationErr = t.publish(event)
	}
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
	return errors.Join(first.copyErr, first.shutdownErr, second.copyErr, second.shutdownErr, publicationErr)
}

func (t *Tunnel) HandleUDP(conn adapter.UDPConn) {
	device := &udpObservedConn{Conn: conn}
	if !t.admit(device) {
		return
	}
	go func() {
		sourceID, identityErr := newNativeConnectionID()
		if identityErr != nil {
			failure := errors.New("UDP_CONNECTION_ID_UNAVAILABLE")
			t.mu.Lock()
			t.errors = append(t.errors, failure)
			t.mu.Unlock()
			t.stop(retirementConnectionIdentityFailed)
			t.finish(device, failure)
			return
		}
		id := conn.ID()
		port := id.LocalPort
		destination := transportDestination(id, "udp")
		virtualDNS := t.isVirtualDNS(id.LocalAddress)
		if virtualDNS && port != 53 {
			err := t.publish(Event{Kind: "dns_service_refused", Destination: destination})
			t.finish(device, err)
			return
		}
		if virtualDNS && t.config.DNSExchange != nil {
			err := t.publish(Event{Kind: "udp_dns_opened", Destination: destination, PacketSource: PacketIOProducer})
			if err == nil {
				err = t.exchangeDNSUDP(device)
			}
			if err != nil {
				err = errors.Join(err, t.publish(Event{Kind: "udp_failed", Destination: destination, Error: err.Error(), DNSExchange: dnsFailureFacts(err), DNSRead: dnsReadFailureFacts(err), DNSWrite: dnsWriteFailureFacts(err)}))
			}
			t.finish(device, err)
			return
		}
		actual := destination.OriginalDestination
		if virtualDNS {
			actual = t.config.DNSAddress
		}
		remote, err := t.config.DialContext(t.ctx, "udp", actual)
		if err != nil {
			socket := "not_created"
			if remote != nil {
				socket = "created"
				t.closeTransport(remote)
			}
			facts := UDPSetupFacts{Producer: UDPSetupProducer, SourceID: sourceID, Phase: UDPSetupDialFailed, PacketSource: PacketIOProducer, RemoteSocket: socket, ApplicationIO: "not_started"}
			err = errors.Join(err, t.publish(Event{Kind: "udp_failed", Destination: destination, ActualDestination: actual, Error: err.Error(), UDPSetup: &facts}))
			t.finish(device, err)
			return
		}
		observedRemote := &udpObservedConn{Conn: remote}
		kind := "udp_opened"
		if port == 53 {
			kind = "udp_dns_opened"
		}
		if err = t.publish(Event{Kind: kind, Destination: destination, ActualDestination: actual, PacketSource: PacketIOProducer}); err != nil {
			// No datagram copy has started. Close the actual remote even when
			// publication retired the tunnel, then preserve that distinct failure.
			t.closeTransport(observedRemote)
			facts := UDPSetupFacts{Producer: UDPSetupProducer, SourceID: sourceID, Phase: UDPSetupPublicationFailed, PacketSource: PacketIOProducer, RemoteSocket: "created", ApplicationIO: "not_started"}
			err = errors.Join(err, t.publish(Event{Kind: "udp_failed", Destination: destination, ActualDestination: actual, Error: err.Error(), UDPSetup: &facts}))
			t.finish(device, err)
			return
		}
		recordFailure := func(cause error, facts *UDPRelayFacts) error {
			return t.publish(Event{Kind: "udp_failed", Destination: destination, Error: cause.Error(), UDPRelay: facts})
		}
		// Each failing copy publishes its exact progress. A second unscoped
		// error here would discard that proof and create an unrelated source gap.
		err = t.pumpDatagrams(device, observedRemote, sourceID, virtualDNS, recordFailure)
		t.closeTransport(observedRemote)
		t.finish(device, err)
	}()
}

func (t *Tunnel) pumpDatagrams(device, remote *udpObservedConn, sourceID string, virtualDNS bool, recordFailure func(error, *UDPRelayFacts) error) error {
	retireCancellation := t.closeOnCancel(remote, device)
	defer retireCancellation()
	copyDatagrams := func(out, in *udpObservedConn, direction, readSource string) error {
		facts := UDPRelayFacts{Producer: UDPRelayProducer, SourceID: sourceID, Direction: direction,
			ReadSource: readSource, PacketSource: PacketIOProducer,
			DeviceQueue: "original_packets_prejournaled_not_proven_empty", RemoteQueue: "unobserved"}
		packet := make([]byte, 65535)
		for {
			beforeRead := in.closedSnapshot()
			n, readErr := in.Read(packet)
			facts.ReadOperations++
			if n > 0 || readErr == nil {
				facts.ReadDatagrams++
			}
			facts.ReadBytes += int64(n)
			facts.LastReadBytes, facts.LastReadResult = int64(n), udpReadResult(readErr)
			facts.LastReadError = ""
			if readErr != nil {
				facts.LastReadError = readErr.Error()
			}
			facts.ReadBeganAfterCloseAttempt = beforeRead.FirstSuccessfulAttempt
			written := 0
			var writeErr error
			if readErr == nil {
				written, writeErr = out.Write(packet[:n])
				if writeErr == nil && written != n {
					writeErr = io.ErrShortWrite
				}
			}
			facts.LastWriteAttempted = readErr == nil
			facts.LastWrittenBytes = int64(written)
			facts.LastWriteError = ""
			if writeErr != nil {
				facts.LastWriteError = writeErr.Error()
			}
			facts.WrittenBytes += int64(written)
			if readErr == nil && writeErr == nil {
				facts.WrittenDatagrams++
			}
			facts.UnforwardedBytes += int64(n - written)
			// TUN owns original packet publication before this socket queue.
			// Retain actual relay failures even during concurrent retirement.
			if cause := errors.Join(readErr, writeErr); cause != nil {
				if !(n == 0 && errors.Is(readErr, net.ErrClosed) && t.ctx.Err() != nil) {
					facts.Close = in.closedSnapshot()
					if virtualDNS && direction == "upstream_to_device" && readErr == nil && written == 0 && n > 0 {
						facts.UndeliveredDNSResponse = packet[:n]
					}
					if publicationErr := recordFailure(cause, &facts); publicationErr != nil {
						return errors.Join(cause, publicationErr)
					}
				}
				return cause
			}
		}
	}
	results := make(chan error, 2)
	go func() { results <- copyDatagrams(remote, device, "device_to_upstream", "gonet_udp_adapter") }()
	go func() { results <- copyDatagrams(device, remote, "upstream_to_device", "protected_udp_socket") }()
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

// recordRetirementLocked is the single transition shared with copy-completion
// observations. The first cause and admission fence cannot be overwritten.
func (t *Tunnel) recordRetirementLocked(reason retirementReason) {
	if t.retirementReason == "" {
		t.retirementReason = reason
		t.closed = true
	}
}

// Stop means an external caller requested resource retirement; internal causes
// use stop directly rather than inferring a more specific caller's intent.
func (t *Tunnel) Stop() { t.stop(retirementExternalStop) }

func (t *Tunnel) stop(reason retirementReason) {
	t.mu.Lock()
	t.recordRetirementLocked(reason)
	t.mu.Unlock()
	t.once.Do(func() {
		t.mu.Lock()
		connections := make([]net.Conn, 0, len(t.connections))
		for conn := range t.connections {
			connections = append(connections, conn)
		}
		t.mu.Unlock()
		t.cancel()
		// The platform resolver owns asynchronous query producers. Fence new
		// queries and wake existing callbacks before waiting for any connection.
		if t.config.CancelDNS != nil {
			if err := t.config.CancelDNS(); err != nil {
				t.mu.Lock()
				t.closeErrors = append(t.closeErrors, err)
				t.mu.Unlock()
			}
		}
		t.readyOnce.Do(func() { close(t.ready) })
		for _, conn := range connections {
			t.closeTransport(conn)
		}
		if err := t.packets.Close(); err != nil {
			t.mu.Lock()
			t.closeErrors = append(t.closeErrors, err)
			t.mu.Unlock()
		}
		if t.link != nil {
			t.link.Close()
		}
		if t.stack != nil {
			t.stack.Close()
		}
		go func() {
			t.wg.Wait()
			if t.link != nil {
				t.link.Wait()
			}
			if t.stack != nil {
				t.stack.Wait()
			}
			close(t.done)
		}()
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
