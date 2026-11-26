package vpntunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

type TCPDestination struct {
	NativeConnectionID  string   `json:"nativeConnectionId,omitempty"`
	Source              string   `json:"source"`
	OriginalDestination string   `json:"originalDestination"`
	Protocol            string   `json:"protocol"`
	Host                string   `json:"host,omitempty"`
	ServerName          string   `json:"serverName,omitempty"`
	ALPN                []string `json:"alpn,omitempty"`
}

func newNativeConnectionID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func validNativeConnectionID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func closeTCPWrite(conn net.Conn) error {
	writer, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.New("TCP_HALF_CLOSE_UNSUPPORTED")
	}
	return writer.CloseWrite()
}

type Event struct {
	Kind                     string              `json:"kind"`
	Destination              TCPDestination      `json:"destination"`
	ActualDestination        string              `json:"actualDestination,omitempty"`
	Error                    string              `json:"error,omitempty"`
	Relay                    *TCPRelayFacts      `json:"relay,omitempty"`
	TCPInspection            *TCPInspectionFacts `json:"tcpInspection,omitempty"`
	TruncatedCarrierResponse bool                `json:"truncatedCarrierResponse,omitempty"`
	ClientStream             *TCPStreamFacts     `json:"clientStream,omitempty"`
	Packet                   *PacketFacts        `json:"packet,omitempty"`
	PacketSource             string              `json:"packetSource,omitempty"`
	UDPRelay                 *UDPRelayFacts      `json:"udpRelay,omitempty"`
	UDPSetup                 *UDPSetupFacts      `json:"udpSetup,omitempty"`
	DNSExchange              *DNSExchangeFacts   `json:"dnsExchange,omitempty"`
	DNSRead                  *DNSReadFacts       `json:"dnsRead,omitempty"`
	DNSWrite                 *DNSWriteFacts      `json:"dnsWrite,omitempty"`
}

func (e Event) CarrierClosedBeforePayload() bool {
	return e.Kind == "tcp_failed" && e.TruncatedCarrierResponse &&
		validNativeConnectionID(e.Destination.NativeConnectionID) &&
		(e.Destination.Protocol == "http" || e.Destination.Protocol == "tls" || e.Destination.Protocol == "opaque") &&
		e.Error == io.ErrUnexpectedEOF.Error() && e.Relay == nil && e.TCPInspection == nil
}

const TCPStreamPrefixBytes = 16 << 10
const TCPClientStreamProducer = "go_vpn_tcp_client_stream"

// Read progress belongs to the original source, before inspection replay or
// carrier writes. Neither a prefix nor a completed reader proves delivery.
type TCPStreamFacts struct {
	Producer       string `json:"producer"`
	Offset         int64  `json:"offset"`
	ReadBytes      int64  `json:"readBytes"`
	ReadSHA256     string `json:"readSha256"`
	Prefix         []byte `json:"prefix"`
	PrefixSHA256   string `json:"prefixSha256"`
	PrefixComplete bool   `json:"prefixComplete"`
	ReadEOF        bool   `json:"readEOF"`
	ReadError      string `json:"readError,omitempty"`
	// Positive only when this owner fences every original local close.
	ReadEOFBeforeLocalClose bool `json:"readEOFBeforeLocalClose"`
}

type TCPStreamObserver struct {
	mu          sync.Mutex
	facts       TCPStreamFacts
	digest      hash.Hash
	localClosed bool
	tracksClose bool
	changed     chan struct{}
}

func NewTCPStreamObserver(producer string, tracksClose bool) *TCPStreamObserver {
	return &TCPStreamObserver{facts: TCPStreamFacts{Producer: producer}, digest: sha256.New(), tracksClose: tracksClose}
}

// Observe is called exactly once for each actual source Read, never for replay.
// The bounded original prefix and digest of all observed bytes are independent.
func (o *TCPStreamObserver) Observe(raw []byte, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	defer o.notifyReadLocked()
	o.facts.ReadBytes += int64(len(raw))
	_, _ = o.digest.Write(raw)
	if remaining := TCPStreamPrefixBytes - len(o.facts.Prefix); remaining > 0 {
		o.facts.Prefix = append(o.facts.Prefix, raw[:min(remaining, len(raw))]...)
	}
	if err == io.EOF {
		o.facts.ReadEOF = true
		o.facts.ReadEOFBeforeLocalClose = o.facts.ReadEOFBeforeLocalClose || o.tracksClose && !o.localClosed
	} else if err != nil {
		if o.facts.ReadError == "" {
			o.facts.ReadError = err.Error()
		} else {
			o.facts.ReadError = errors.Join(errors.New(o.facts.ReadError), err).Error()
		}
	}
}

func (o *TCPStreamObserver) BeforeLocalClose() {
	o.mu.Lock()
	o.localClosed = true
	o.notifyReadLocked()
	o.mu.Unlock()
}

func (o *TCPStreamObserver) notifyReadLocked() {
	if o.changed != nil {
		close(o.changed)
		o.changed = nil
	}
}

// A protocol owner may explain a raw Read error, but cannot explain away this
// observer's actual local-close fence. Preserve both facts for that decision.
type TCPInputCheckpointSourceEndedError struct {
	LocalClosed bool
}

func (*TCPInputCheckpointSourceEndedError) Error() string {
	return "TCP_INPUT_CHECKPOINT_SOURCE_ENDED"
}

// AwaitReadPrefix joins only this observer's original Read results. It neither
// reads the socket nor changes its deadline, and never substitutes a producer's
// send completion for bytes actually returned to the host reader.
func (o *TCPStreamObserver) AwaitReadPrefix(ctx context.Context, size int64, sha256 string) (*TCPStreamFacts, error) {
	for {
		o.mu.Lock()
		if o.changed == nil {
			o.changed = make(chan struct{})
		}
		facts := o.snapshotLocked()
		wake, closed := o.changed, o.localClosed
		o.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return facts, err
		}
		if closed || facts.ReadError != "" {
			return facts, &TCPInputCheckpointSourceEndedError{LocalClosed: closed}
		}
		if facts.ReadBytes >= size {
			if facts.ReadBytes != size || facts.ReadSHA256 != sha256 {
				return facts, errors.New("TCP_INPUT_CHECKPOINT_PREFIX_MISMATCH")
			}
			return facts, nil
		}
		if facts.ReadEOF {
			return facts, errors.New("TCP_INPUT_CHECKPOINT_PREFIX_NOT_DELIVERED")
		}
		select {
		case <-ctx.Done():
			return facts, ctx.Err()
		case <-wake:
		}
	}
}

func (o *TCPStreamObserver) Snapshot() *TCPStreamFacts {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.snapshotLocked()
}

func (o *TCPStreamObserver) snapshotLocked() *TCPStreamFacts {
	facts := o.facts
	facts.Prefix = bytes.Clone(facts.Prefix)
	facts.ReadSHA256 = hex.EncodeToString(o.digest.Sum(nil))
	prefixHash := sha256.Sum256(facts.Prefix)
	facts.PrefixSHA256 = hex.EncodeToString(prefixHash[:])
	facts.PrefixComplete = int64(len(facts.Prefix)) == facts.ReadBytes
	return &facts
}

// Retainability validates source bytes, not their protocol or completeness.
func (f *TCPStreamFacts) Valid(producer string) bool {
	if f == nil || f.Producer != producer || f.Offset != 0 || f.ReadBytes < 0 ||
		len(f.Prefix) > TCPStreamPrefixBytes || int64(len(f.Prefix)) > f.ReadBytes ||
		f.PrefixComplete != (int64(len(f.Prefix)) == f.ReadBytes) ||
		len(f.ReadSHA256) != 64 || strings.Trim(f.ReadSHA256, "0123456789abcdef") != "" {
		return false
	}
	h := sha256.Sum256(f.Prefix)
	return f.PrefixSHA256 == hex.EncodeToString(h[:]) && (!f.PrefixComplete || f.ReadSHA256 == f.PrefixSHA256) &&
		(!f.ReadEOFBeforeLocalClose || f.ReadEOF)
}

func (e Event) RetainableClientStream() bool {
	return (e.Kind == "tcp_observed" || e.Kind == "tcp_retired" || e.Kind == "tcp_failed") &&
		validNativeConnectionID(e.Destination.NativeConnectionID) && e.ClientStream.Valid(TCPClientStreamProducer)
}

type observedTCPConn struct {
	adapter.TCPConn
	observer *TCPStreamObserver
}

func (c *observedTCPConn) Read(raw []byte) (int, error) {
	n, err := c.TCPConn.Read(raw)
	c.observer.Observe(raw[:n], err)
	return n, err
}

func (c *observedTCPConn) Close() error {
	c.observer.BeforeLocalClose()
	return c.TCPConn.Close()
}

// Inspection is of a fresh client's original offset-zero TCP stream. The
// positive retirement observation belongs to Tunnel, not the parser's error.
type TCPInspectionFacts struct {
	Producer                   string `json:"producer"`
	Phase                      string `json:"phase"`
	ClientOffset               *int64 `json:"clientOffset"`
	ClientBytes                *int64 `json:"clientBytes"`
	ReadResult                 string `json:"readResult"`
	CompletionBeforeRetirement bool   `json:"completionBeforeRetirement"`
	ApplicationIngress         string `json:"applicationIngress"`
}

func (e Event) EmptyBeforeApplication() bool {
	f := e.TCPInspection
	return e.Kind == "tcp_failed" && validNativeConnectionID(e.Destination.NativeConnectionID) && f != nil &&
		f.Producer == "go_vpn_tcp_initial_inspection" && f.Phase == "initial_client_read" &&
		f.ClientOffset != nil && *f.ClientOffset == 0 && f.ClientBytes != nil && *f.ClientBytes == 0 &&
		f.ReadResult == "eof" && f.CompletionBeforeRetirement && f.ApplicationIngress == "not_started"
}

type tcpInspectionError struct {
	cause error
	facts TCPInspectionFacts
}

func (e *tcpInspectionError) Error() string { return e.cause.Error() }
func (e *tcpInspectionError) Unwrap() error { return e.cause }

// Count source reads before the prefix writer: its capacity error must never
// turn bytes already read from the client into a zero-byte proof.
type tcpInspectionReader struct {
	io.Reader
	bytes  int64
	result string
}

func (r *tcpInspectionReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	r.bytes += int64(n)
	switch {
	case err == io.EOF:
		r.result = "eof"
	case err != nil:
		r.result = "read_error"
	default:
		r.result = "data"
	}
	return n, err
}

func (r *tcpInspectionReader) failure(phase string, err error) error {
	offset, count := int64(0), r.bytes
	ingress := "inspection_started"
	if phase == "initial_client_read" {
		ingress = "not_started"
	}
	return &tcpInspectionError{cause: err, facts: TCPInspectionFacts{Producer: "go_vpn_tcp_initial_inspection",
		Phase: phase, ClientOffset: &offset, ClientBytes: &count, ReadResult: r.result, ApplicationIngress: ingress}}
}

type TCPRelayDirectionFacts struct {
	Direction string `json:"direction"`
	Bytes     int64  `json:"bytes"`
	// This is the owner's lock-ordered observation after io.Copy returns,
	// not an absolute timestamp of its physical return or proof of App reads.
	CopyCompletionBeforeRetirement bool `json:"copyCompletionBeforeRetirement"`
	// EOF only means io.Copy returned nil. Local retirement can produce it.
	EOF                 bool   `json:"eof"`
	CopyError           string `json:"copyError,omitempty"`
	ShutdownAttempted   bool   `json:"shutdownAttempted"`
	ShutdownError       string `json:"shutdownError,omitempty"`
	ShutdownDisposition string `json:"shutdownDisposition"`
}

// Retired relay producers are not a successful capture or socket-close proof.
// Keep the original errors before pump's exact double-EOF normalization.
type TCPRelayFacts struct {
	DeviceToCarrier  TCPRelayDirectionFacts `json:"deviceToCarrier"`
	CarrierToDevice  TCPRelayDirectionFacts `json:"carrierToDevice"`
	Cancelled        bool                   `json:"cancelled"`
	RetirementReason string                 `json:"retirementReason"`
}

func (t *Tunnel) publish(event Event) error {
	if t.config.OnEvent == nil {
		return nil
	}
	if err := t.config.OnEvent(event); err != nil {
		t.mu.Lock()
		t.errors = append(t.errors, err)
		t.mu.Unlock()
		t.stop(retirementEventPublicationFailed)
		return err
	}
	return nil
}

func transportDestination(id *stack.TransportEndpointID, protocol string) TCPDestination {
	return TCPDestination{Source: net.JoinHostPort(id.RemoteAddress.String(), strconv.Itoa(int(id.RemotePort))), OriginalDestination: net.JoinHostPort(id.LocalAddress.String(), strconv.Itoa(int(id.LocalPort))), Protocol: protocol}
}

type prefixBuffer struct{ bytes.Buffer }

func (b *prefixBuffer) Write(raw []byte) (int, error) {
	if len(raw) > http.DefaultMaxHeaderBytes-b.Len() {
		return 0, errors.New("TCP_PROTOCOL_PREFIX_TOO_LARGE")
	}
	return b.Buffer.Write(raw)
}

// TLS parsing uses the standard library's actual ClientHello parser. The
// inspection connection never writes its synthetic server alerts to the App.
// Every consumed byte is replayed unchanged to the selected upstream stream.
type helloProbe struct {
	net.Conn
	reader io.Reader
}

func (p *helloProbe) Read(raw []byte) (int, error)  { return p.reader.Read(raw) }
func (p *helloProbe) Write(raw []byte) (int, error) { return len(raw), nil }
func (p *helloProbe) SetDeadline(time.Time) error   { return nil }

func inspectTCP(ctx context.Context, conn adapter.TCPConn) (TCPDestination, io.Reader, error) {
	destination := transportDestination(conn.ID(), "opaque")
	var prefix prefixBuffer
	source := &tcpInspectionReader{Reader: conn}
	reader := bufio.NewReader(io.TeeReader(source, &prefix))
	first, err := reader.Peek(1)
	if err != nil {
		return destination, nil, source.failure("initial_client_read", err)
	}
	if first[0] == 0x16 {
		observed := errors.New("CLIENT_HELLO_OBSERVED")
		probe := tls.Server(&helloProbe{Conn: conn, reader: reader}, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			destination.Protocol = "tls"
			destination.ServerName = hello.ServerName
			destination.ALPN = append([]string{}, hello.SupportedProtos...)
			return nil, observed
		}})
		if err := probe.HandshakeContext(ctx); !errors.Is(err, observed) {
			return destination, nil, source.failure("tls_client_hello", err)
		}
	} else if isHTTPPrefix(reader) {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return destination, nil, source.failure("http_request_headers", err)
		}
		destination.Protocol, destination.Host = "http", request.Host
		// HTTP/2 prior knowledge belongs to the same HTTP carrier. The full
		// preface and every buffered byte are replayed for Engine to select
		// its HTTP protocol owner; no new carrier protocol is introduced.
	}
	return destination, io.MultiReader(bytes.NewReader(prefix.Bytes()), conn), nil
}

// Unknown and extension-method prefixes stay opaque. An uppercase byte alone
// is not evidence of HTTP (for example SSH's client identification string).
func isHTTPPrefix(reader *bufio.Reader) bool {
	methods := []string{"GET ", "HEAD ", "POST ", "PUT ", "DELETE ", "OPTIONS ", "TRACE ", "CONNECT ", "PATCH ", "PRI "}
	for length := 1; ; length++ {
		prefix, err := reader.Peek(length)
		if err != nil {
			return false
		}
		candidate := false
		for _, method := range methods {
			if strings.HasPrefix(method, string(prefix)) {
				if len(method) == length {
					return true
				}
				candidate = true
			}
		}
		if !candidate {
			return false
		}
	}
}

// Retired becomes true only after packet I/O, netstack and all admitted
// transports have exited. A Wait deadline is not a retirement receipt.
func (t *Tunnel) Retired() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}
