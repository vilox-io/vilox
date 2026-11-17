package netplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

const (
	transportLayerTCP            = "tcp"
	transportLayerTLSApplication = "tls_application"
)

// Application offsets start after this connection's completed downstream TLS
// handshake. They never describe original TCP offsets or encrypted TLS bytes.
type opaqueTLSLayer struct {
	HandshakeComplete  bool   `json:"handshakeComplete"`
	Version            uint16 `json:"version"`
	CipherSuite        uint16 `json:"cipherSuite"`
	ServerName         string `json:"serverName"`
	NegotiatedProtocol string `json:"negotiatedProtocol"`
}

func (f *opaqueTLSLayer) valid() bool {
	return f != nil && f.HandshakeComplete && (f.Version == tls.VersionTLS12 || f.Version == tls.VersionTLS13) && f.CipherSuite != 0 && f.NegotiatedProtocol == ""
}

// Inspection retains only the bytes actually read, within the existing shared
// capture budget. Exhaustion stops inspection before another source read.
type protocolPrefixReader struct {
	reader io.Reader
	prefix *captureBuffer
}

func (r *protocolPrefixReader) Read(data []byte) (int, error) {
	remaining := cap(r.prefix.data) - r.prefix.Len()
	if remaining == 0 {
		// Preserve the HTTP owner's existing request-header size boundary.
		capacity := min(http.DefaultMaxHeaderBytes, cap(r.prefix.data)*2)
		if capacity <= cap(r.prefix.data) || !r.prefix.reserve(capacity) {
			return 0, errors.New("TRANSPARENT_PROTOCOL_PREFIX_LIMIT")
		}
		remaining = cap(r.prefix.data) - r.prefix.Len()
	}
	if len(data) > remaining {
		data = data[:remaining]
	}
	n, err := r.reader.Read(data)
	r.prefix.data = append(r.prefix.data, data[:n]...)
	return n, err
}

// Replay owns the original offset-zero bytes until its reader consumes them.
// Releasing them early keeps the protocol inspection budget independent of a
// long-lived HTTP connection or opaque relay.
type protocolReplayConn struct {
	net.Conn
	prefix           *captureBuffer
	offset           int
	pendingReadError error
}

func (c *protocolReplayConn) Read(data []byte) (int, error) {
	if c.offset < c.prefix.Len() {
		n := copy(data, c.prefix.data[c.offset:])
		c.offset += n
		if c.offset == c.prefix.Len() {
			c.prefix.close()
			err := c.pendingReadError
			c.pendingReadError = nil
			return n, err
		}
		return n, nil
	}
	return c.Conn.Read(data)
}

// The original retirement reader owns this demand and records its TLS/parser
// tickets. Replay passes the first plaintext octet to the selected H2 server
// without another source read or another accounting of those bytes. It does
// not parse a second protocol or change ServeConn's own timeout policy.
func probeNativeHTTP2Application(owner *retiringTunnelHTTPConn, prefix *captureBuffer) (net.Conn, error) {
	if !prefix.reserve(1) {
		return owner, errors.New("TRANSPARENT_PROTOCOL_PREFIX_LIMIT")
	}
	var first [1]byte
	n, err := owner.Read(first[:])
	if n == 0 {
		return owner, err
	}
	prefix.data = append(prefix.data, first[:n]...)
	return &protocolReplayConn{Conn: owner, prefix: prefix, pendingReadError: err}, nil
}

// The standard library parses the actual ClientHello. Probe alerts and context
// cancellation cannot write to or close the original connection.
type transparentHelloProbe struct {
	net.Conn
	reader io.Reader
}

func (c *transparentHelloProbe) Read(data []byte) (int, error)  { return c.reader.Read(data) }
func (c *transparentHelloProbe) Write(data []byte) (int, error) { return len(data), nil }
func (c *transparentHelloProbe) Close() error                   { return nil }
func (c *transparentHelloProbe) SetDeadline(time.Time) error    { return nil }

func (t *transparentIngress) protocolPrefix() *captureBuffer {
	return &captureBuffer{pool: t.n.captureMemory, workspace: t.l.workspaceID}
}

// An offer for a supported HTTP protocol permits the existing HTTP TLS owner.
// An absent ALPN offer still needs application inspection: HTTP/1.1 does not
// require ALPN. Other offers are relayed unchanged and remain unknown to HTTP
// coverage; an offer alone does not prove what the upstream selected.
func (t *transparentIngress) inspectTLSHello(source net.Conn, prefix *captureBuffer) (net.Conn, bool) {
	if !prefix.reserve(contracts.NetworkStreamChunkBytes) {
		return source, false
	}
	replay := &protocolReplayConn{Conn: source, prefix: prefix}
	// A gateway leaves unknown streams owned until real bytes/EOF/cancel;
	// a sniff deadline must not silently change them into opaque relay.
	boundedInspection := t.c.capture == nil || !t.c.capture.GatewayTCP
	if boundedInspection {
		if err := source.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return replay, false
		}
	}
	observed := errors.New("TRANSPARENT_CLIENT_HELLO_OBSERVED")
	var protocols []string
	probe := tls.Server(&transparentHelloProbe{Conn: source, reader: &protocolPrefixReader{reader: source, prefix: prefix}}, &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			protocols = append([]string{}, hello.SupportedProtos...)
			return nil, observed
		},
	})
	err := probe.HandshakeContext(t.ctx)
	if boundedInspection {
		if resetErr := source.SetReadDeadline(time.Time{}); resetErr != nil {
			return replay, false
		}
	}
	if !errors.Is(err, observed) {
		return replay, false
	}
	if len(protocols) == 0 {
		return replay, true
	}
	for _, protocol := range protocols {
		if protocol == "h2" || protocol == "http/1.1" {
			return replay, true
		}
	}
	return replay, false
}

// A complete HTTP request line (including extension methods), or the complete
// HTTP/2 preface, is positive HTTP evidence. A truncated/invalid candidate is
// unknown. Only the separate exclusion parser can prove non-HTTP grammar.
func inspectApplicationHTTP(reader *bufio.Reader) (httpProtocol bool, useH2 bool, err error) {
	useH2, err = tunnelHTTP2PriorKnowledge(reader)
	if err != nil || useH2 {
		return useH2, useH2, err
	}
	for {
		first, err := reader.Peek(1)
		if err != nil {
			return false, false, err
		}
		if requestDomainExclusionForLayerPrefix(first, transportLayerTLSApplication) != nil {
			return false, false, nil
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			return false, false, err
		}
		// RFC 9112 permits leading empty lines. Inspection skips them only
		// to find the request line; replay retains every original octet for
		// the existing HTTP parser and its acceptance/error semantics.
		if line == "\r\n" || line == "\n" {
			continue
		}
		request, err := http.ReadRequest(bufio.NewReader(strings.NewReader(line + "\r\n")))
		if err != nil {
			return false, false, err
		}
		return request.ProtoMajor == 1 && (request.ProtoMinor == 0 || request.ProtoMinor == 1), false, nil
	}
}

func (t *transparentIngress) inspectTLSApplication(source net.Conn, prefix *captureBuffer) (net.Conn, bool, bool) {
	if !prefix.reserve(contracts.NetworkStreamChunkBytes) {
		return source, false, false
	}
	replay := &protocolReplayConn{Conn: source, prefix: prefix}
	boundedInspection := t.c.capture == nil || !t.c.capture.GatewayTCP
	if boundedInspection {
		if err := source.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return replay, false, false
		}
	}
	httpProtocol, useH2, err := inspectApplicationHTTP(bufio.NewReader(&protocolPrefixReader{reader: source, prefix: prefix}))
	if boundedInspection {
		if resetErr := source.SetReadDeadline(time.Time{}); resetErr != nil {
			return replay, false, false
		}
	}
	// A clean TLS close_notify with no application octets still uses the
	// existing retirement owner to prove an actually empty connection.
	if errors.Is(err, io.EOF) && prefix.Len() == 0 {
		return replay, true, false
	}
	return replay, httpProtocol, useH2
}

func (t *transparentIngress) relayOpaque(source net.Conn, layer string, secure *tls.Conn) string {
	t.mu.Lock()
	t.opaqueLayer = layer
	if secure != nil {
		state := secure.ConnectionState()
		t.opaqueTLS = &opaqueTLSLayer{HandshakeComplete: state.HandshakeComplete, Version: state.Version,
			CipherSuite: state.CipherSuite, ServerName: state.ServerName, NegotiatedProtocol: state.NegotiatedProtocol}
	}
	t.mu.Unlock()
	if err := t.gap("transparent_opaque_undecoded"); err != nil {
		return "transparent_opaque_evidence_failed"
	}
	if err := t.event("network.protocol_boundary", "open", ""); err != nil {
		return "transparent_opaque_evidence_failed"
	}
	return t.pumpOpaque(source)
}

func (t *transparentIngress) opaqueUpstream() (net.Conn, error) {
	upstream, err := t.dial(t.ctx, "tcp", t.endpoint())
	if err != nil || t.opaqueLayer != transportLayerTLSApplication {
		return upstream, err
	}
	config := t.transport.TLSClientConfig.Clone()
	// The application layer was selected without ALPN. Do not change the
	// upstream protocol while relaying those same application bytes.
	config.NextProtos = nil
	secure := tls.Client(upstream, config)
	handshake, cancel := context.WithTimeout(t.ctx, 10*time.Second)
	defer cancel()
	if err := secure.HandshakeContext(handshake); err != nil {
		return nil, err
	}
	return secure, nil
}
