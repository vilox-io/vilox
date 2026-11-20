package netplane

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpntunnel"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/andybalholm/brotli"
	"golang.org/x/net/http/httpguts"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type boundKey struct{}
type boundConn struct {
	capture       *captureIngressSource
	hostRoute     *contracts.HostRouteFlowSource
	explicitProxy *contracts.ExplicitProxyFlowSource
	net.Conn
	owner                *Netplane
	listener             *listener
	binding              *runtimeBinding
	sourceContext        context.Context
	cancelSource         context.CancelFunc
	sourceGrant          requestSourceGrant
	sourceWork           bindingActivity
	sourceClosed         bool
	sourceCloseConfirmed bool
	sourceRetired        bool
	sourceHTTP           bool
	sourceID             string
	sourceTunnelID       string
	sourceNativeID       string
	sourceErr            error
	sourceRetirementErr  error
	liveInputOwners      map[string]*transparentIngress // mu; actual protocol owners, never inferred from Flow
	active               atomic.Int64
	upgraded             atomic.Bool
	mu                   sync.Mutex
	draining             bool
	drainContext         context.Context
	idle                 chan struct{}
	idleClosed           bool
	transportActive      bool
	h2                   *http.Server
	h2Done               chan struct{}
	h2Shutdown           sync.Once
	proxyPreface         [len(proxyHTTP2Preface)]byte
	proxyPrefaceSize     int
	proxyPrefaceDone     atomic.Bool
	writeMu              sync.Mutex
	closeOnce            sync.Once
	closeErr             error
}

// A CONNECT producer owns its tunnel until Serve returns, but only requests
// and streams count as business work. Seal admission before observing idle so
// a keepalive request cannot enter the old binding after the drain decision.
func (c *boundConn) enterRequest() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.draining {
		return false
	}
	c.active.Add(1)
	c.updateIdle()
	return true
}

func (c *boundConn) leaveRequest() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active.Add(-1)
	c.updateIdle()
}

// HTTP/1 StateIdle follows finishRequest's final flush; HTTP/2 uses it when
// streams retire. H2's separate ServeConn receipt below also covers final
// buffered END_STREAM/trailers, which may follow the handler's return.
func (c *boundConn) connectionState(state http.ConnState) {
	c.mu.Lock()
	c.transportActive = state == http.StateActive
	release := c.sourceHTTP && (state == http.StateClosed || state == http.StateHijacked)
	if release {
		c.sourceHTTP = false
	}
	c.updateIdle()
	c.mu.Unlock()
	if release {
		c.leaveSource()
	}
}

func (c *boundConn) updateIdle() {
	if c.active.Load() == 0 && !c.transportActive {
		if c.idle == nil {
			c.idle = make(chan struct{})
		}
		if !c.idleClosed {
			close(c.idle)
			c.idleClosed = true
		}
	} else if c.idle == nil || c.idleClosed {
		c.idle = make(chan struct{})
		c.idleClosed = false
	}
}
func (c *boundConn) isIdle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active.Load() == 0 && !c.transportActive
}

func (c *boundConn) beginDrain(ctx context.Context) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.draining = true
	c.drainContext = ctx
	c.updateIdle()
	return c.idle
}

// Hijacked HTTP connections never receive StateClosed. Track the actual socket
// lifetime here for HTTP, CONNECT and WebSocket alike; active handlers retain
// their independent binding ownership until publication has finished.
func (c *boundConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.sourceClosed = true
		c.cancelSource()
		c.mu.Unlock()
		err := c.Conn.Close()
		c.mu.Lock()
		c.closeErr = err
		c.sourceCloseConfirmed = err == nil || errors.Is(err, net.ErrClosed)
		c.mu.Unlock()
		c.finishSource(false)
	})
	return c.closeErr
}

func (c *boundConn) Read(b []byte) (int, error) {
	select {
	case <-c.binding.Ready:
		n, err := c.Conn.Read(b)
		c.observeProxyHTTP2Preface(b[:n])
		return n, err
	case <-c.sourceContext.Done():
		return 0, c.sourceContext.Err()
	}
}
func (c *boundConn) goAway() <-chan struct{} {
	c.mu.Lock()
	h := c.h2
	done := c.h2Done
	ctx := c.drainContext
	c.mu.Unlock()
	if h == nil {
		return nil
	}
	// ConfigureServer registers the actual H2 graceful shutdown with this base
	// server. Let the protocol owner flush terminal frames and retire its streams;
	// writing a raw GOAWAY cannot prove those writes have finished.
	c.h2Shutdown.Do(func() {
		go func() { _ = h.Shutdown(ctx) }()
	})
	return done
}

type writeConn struct {
	net.Conn
	mu sync.Mutex
}

func (c *writeConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Conn.Write(b)
}

type boundListener struct {
	net.Listener
	n        *Netplane
	l        *listener
	endpoint *attemptEndpoint
}

func (b *boundListener) Accept() (net.Conn, error) {
	for {
		c, e := b.Listener.Accept()
		if e != nil {
			return nil, e
		}
		host, _, e := net.SplitHostPort(c.RemoteAddr().String())
		if e != nil || host != b.l.sourceAddress {
			c.Close()
			continue
		}
		b.n.mu.Lock()
		current := b.l.current
		if b.endpoint != nil {
			current = b.endpoint.current
			if b.endpoint.closing || b.l.endpoints[b.endpoint.info.AttemptID] != b.endpoint {
				current = nil
			}
		} else if current != nil && current.Info.OwnerScope != "manual" {
			current = nil
		}
		if b.l.closing || b.l.retiring || current == nil || len(b.l.conns) >= 128 {
			b.n.mu.Unlock()
			c.Close()
			continue
		}
		var source *contracts.ExplicitProxyFlowSource
		if isExplicitProxyCapture(b.l.session) {
			var err error
			source, err = b.n.explicitProxySocketLocked(b.l, current, b.Listener.Addr(), c)
			if err != nil {
				b.n.mu.Unlock()
				c.Close()
				continue
			}
		}
		bc := b.n.newBoundConnLocked(b.l, c, current)
		bc.explicitProxy = source
		if err := b.n.registerSourceLocked(bc); err != nil {
			b.n.mu.Unlock()
			c.Close()
			return nil, err
		}
		b.l.conns[bc] = true
		b.n.mu.Unlock()
		return bc, nil
	}
}

type captureFailure struct{ err error }

type capture struct {
	reader          io.Reader
	hash            hash.Hash
	prefix          captureBuffer
	total           int64
	limit           int
	truncated       bool
	memoryExhausted bool
	eof             bool
	expected        int64
	completed       bool
	complete        func(*capture) error
	completionErr   atomic.Pointer[captureFailure]
	bodyRef         string
	live            func([]byte)
}

const maxCapturedBody = contracts.MaxCapturedBodyBytes

func newCapture(r io.Reader, memory *captureMemory, workspace string) *capture {
	return &capture{reader: r, hash: sha256.New(), limit: maxCapturedBody, expected: -1, prefix: captureBuffer{pool: memory, workspace: workspace}}
}
func (c *capture) Read(b []byte) (int, error) {
	n, e := c.reader.Read(b)
	if e == io.EOF {
		c.eof = true
	}
	if n > 0 {
		if c.live != nil {
			c.live(b[:n])
		}
		c.hash.Write(b[:n])
		c.total += int64(n)
		keep := c.limit - c.prefix.Len()
		if keep > n {
			keep = n
		}
		if keep > 0 && !c.truncated {
			if !c.prefix.append(b[:keep]) {
				c.memoryExhausted = true
				c.truncated = true
			}
		}
		c.truncated = c.truncated || c.total > int64(c.limit)
	}
	if c.complete != nil && !c.completed && (c.eof || c.expected >= 0 && c.total == c.expected) {
		c.completed = true
		if err := c.complete(c); err != nil {
			c.completionErr.Store(&captureFailure{err: err})
			return n, err
		}
	}
	return n, e
}
func (c *capture) completionError() error {
	if failure := c.completionErr.Load(); failure != nil {
		return failure.err
	}
	return nil
}
func (c *capture) digest() string { return hex.EncodeToString(c.hash.Sum(nil)) }

type websocketFrame struct {
	Direction string `json:"direction"`
	Seq       int    `json:"seq"`
	Opcode    byte   `json:"opcode"`
	Fin       bool   `json:"fin"`
	RSV1      bool   `json:"rsv1"`
	RSV2      bool   `json:"rsv2"`
	RSV3      bool   `json:"rsv3"`
	Masked    bool   `json:"masked"`
	Payload   []byte `json:"payloadBase64"`
}

type websocketCapture struct {
	mu                         sync.Mutex
	bytes                      int
	truncated, memoryExhausted bool
	reservedFrames             int
	totalFrames                int64
	pool                       *captureMemory
	workspace                  string
	stream                     *streamCapture
	active                     map[*captureBuffer]bool
}

const websocketFrameMemory = 256

func (c *websocketCapture) beginFrame(length uint64) *captureBuffer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return nil
	}
	if c.reservedFrames >= contracts.MaxWebSocketFrames || length > uint64(maxCapturedBody-c.bytes) {
		c.truncated = true
		if c.stream != nil {
			c.stream.markFailure("stream_frame_budget_exhausted")
		}
		return nil
	}
	buffer := &captureBuffer{pool: c.pool, workspace: c.workspace, data: []byte{}}
	if !c.pool.acquire(c.workspace, websocketFrameMemory) {
		c.truncated = true
		c.memoryExhausted = true
		if c.stream != nil {
			c.stream.markFailure("capture_memory_budget_exhausted")
		}
		return nil
	}
	if !buffer.reserve(int(length)) {
		c.pool.release(c.workspace, websocketFrameMemory)
		c.truncated = true
		c.memoryExhausted = true
		if c.stream != nil {
			c.stream.markFailure("capture_memory_budget_exhausted")
		}
		return nil
	}
	c.bytes += int(length)
	c.reservedFrames++
	if c.active == nil {
		c.active = map[*captureBuffer]bool{}
	}
	c.active[buffer] = true
	return buffer
}
func (c *websocketCapture) add(frame websocketFrame, payload *captureBuffer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totalFrames++
	if payload == nil {
		return false
	}
	delete(c.active, payload)
	if c.stream == nil {
		payload.close()
		c.pool.release(c.workspace, websocketFrameMemory)
		c.truncated = true
		return false
	}
	accepted := c.stream.frame(frame, payload)
	if !accepted {
		c.truncated = true
	}
	return accepted
}
func (c *websocketCapture) snapshot() (bool, bool, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated, c.memoryExhausted, c.totalFrames
}
func (c *websocketCapture) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for buffer := range c.active {
		buffer.close()
		c.pool.release(c.workspace, websocketFrameMemory)
	}
	c.active = nil
}

func grpcFrameCount(raw []byte) int64 {
	var count int64
	for len(raw) >= 5 {
		length := int(binary.BigEndian.Uint32(raw[1:5]))
		if length < 0 || length > len(raw)-5 {
			break
		}
		count++
		raw = raw[5+length:]
	}
	return count
}

func trailerMap(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	return headerMap(h)
}

// Request metadata is shared by body admission and final rule selection. Query
// parsing stays lazy for requests whose candidate rules do not use it.
type requestMatch struct {
	request  *http.Request
	query    url.Values
	patterns map[string]*regexp.Regexp
}

// ruleMatch applies the most specific matching rule. This makes a broad
// fallback safe to place before or after a narrow request and keeps equal
// specificity deterministic by retaining declaration order.
func ruleMatch(rule Rule, match *requestMatch) (bool, int) {
	r := match.request
	host := r.URL.Hostname()
	if host == "" {
		host = r.Host
	}
	if rule.Method != "" && !strings.EqualFold(rule.Method, r.Method) {
		return false, 0
	}
	if rule.URL != "" && rule.URL != r.URL.String() {
		return false, 0
	}
	if rule.Host != "" && !strings.EqualFold(rule.Host, host) {
		return false, 0
	}
	if rule.Path != "" && rule.Path != r.URL.Path {
		return false, 0
	}
	if rule.PathRegex != "" && !match.patterns[rule.PathRegex].MatchString(r.URL.Path) {
		return false, 0
	}
	for key, expected := range rule.RequestHeaders {
		if len(r.Header.Values(key)) == 0 || r.Header.Get(key) != expected {
			return false, 0
		}
	}
	if len(rule.Query) > 0 && match.query == nil {
		match.query = r.URL.Query()
	}
	for key, expected := range rule.Query {
		if _, present := match.query[key]; !present || match.query.Get(key) != expected {
			return false, 0
		}
	}
	score := 0
	if rule.Method != "" {
		score += 4
	}
	if rule.URL != "" {
		score += 12
	}
	if rule.Host != "" {
		score += 4
	}
	if rule.Path != "" {
		score += 4
	}
	if rule.PathRegex != "" {
		score += 2
	}
	score += len(rule.RequestHeaders) * 2
	score += len(rule.Query) * 2
	return true, score
}

func selectRule(rules []Rule, match *requestMatch) *Rule {
	var selected *Rule
	best := -1
	for i := range rules {
		matched, score := ruleMatch(rules[i], match)
		if matched && score > best {
			selected = &rules[i]
			best = score
		}
	}
	return selected
}
func headerMap(h http.Header) map[string]string {
	out := map[string]string{}
	for k, vs := range h {
		out[k] = strings.Join(vs, ", ")
	}
	return out
}
func removeHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, k := range strings.Split(v, ",") {
			h.Del(strings.TrimSpace(k))
		}
	}
	for _, k := range []string{"Connection", "Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(k)
	}
}
func removeRequestHop(outgoing, incoming http.Header) {
	removeHop(outgoing)
	// HTTP/2 permits only this TE value. Read the original request because
	// Connection may have nominated TE for removal along with other hop fields.
	if httpguts.HeaderValuesContainsToken(incoming.Values("Te"), "trailers") {
		outgoing.Set("Te", "trailers")
	}
}
func (n *Netplane) handle(l *listener, w http.ResponseWriter, r *http.Request) {
	c, ok := r.Context().Value(boundKey{}).(*boundConn)
	if !ok {
		http.Error(w, "missing connection ownership", 500)
		return
	}
	if n.serveCaptureMaterials(l, w, r) {
		return
	}
	n.mu.Lock()
	packetAdmissionErr := n.admitIOSPacketRequestLocked(c)
	n.mu.Unlock()
	if packetAdmissionErr != nil {
		http.Error(w, packetAdmissionErr.Error(), http.StatusForbidden)
		return
	}
	if !n.explicitProxyRequestAllowed(l, c) {
		http.Error(w, "explicit proxy scope is not admitted", http.StatusForbidden)
		return
	}
	if isProxyHTTP2Preface(r) {
		n.serveProxyHTTP2(l, c, w)
		return
	}
	r.Header.Del("Proxy-Authorization")
	if r.Method == http.MethodConnect {
		n.connect(l, c, w, r)
		return
	}
	n.forward(l, c, w, r)
}

const httpConnectWireProducer = "go_http_connect_source"

type httpConnectSourceKey struct{}
type httpConnectRequest struct {
	source   *httpConnectSource
	metadata []byte
}

type httpConnectRequestFacts struct {
	Producer            string   `json:"producer"`
	Authority           string   `json:"authority"`
	RequestFlowIDs      []string `json:"requestFlowIds"`
	AcknowledgedSHA256  string   `json:"acknowledgedSha256"`
	Error               string   `json:"error"`
	WireReadErrors      int64    `json:"wireReadErrors"`
	OwnedWireReadErrors int64    `json:"ownedWireReadErrors"`
}

// This identity belongs to the host's accepted CONNECT, not a native kernel
// connection or an application-proxy endpoint. Each actual Flow is linked while
// its original handler still owns the request metadata.
type httpConnectSource struct {
	mu              sync.Mutex
	transport       *http.Transport
	wire            *vpntunnel.TCPStreamObserver
	authority       string
	flowIDs         []string
	acknowledgments hash.Hash
	flowErr         error
	readErrors      []error
	requestProtocol int
}

func (s *httpConnectSource) request(in *http.Request) *http.Request {
	var metadata bytes.Buffer
	var err error
	if retiring, ok := in.Context().Value(tunnelHTTPRetirementKey{}).(*retiringTunnelHTTPConn); ok {
		retiring.mu.Lock()
		switch in.ProtoMajor {
		case 1:
			if retiring.http1 == nil || retiring.http1.failure != "" || retiring.http1Upgraded {
				err = errors.New("HTTP_CONNECT_REQUEST_PREFIX_UNCONFIRMED")
			}
		case 2:
			// The original H2 framing owner bounds the complete request set;
			// this handler owns its separate canonical metadata acknowledgment.
			if retiring.http2 == nil {
				err = errors.New("HTTP_CONNECT_REQUEST_PREFIX_UNCONFIRMED")
			}
		default:
			err = errors.New("HTTP_CONNECT_REQUEST_PREFIX_UNCONFIRMED")
		}
		retiring.mu.Unlock()
	} else {
		err = errors.New("HTTP_CONNECT_REQUEST_OWNER_UNCONFIRMED")
	}
	if err == nil && in.ProtoMajor == 1 {
		err = http1RequestAcknowledgment(in, &metadata)
	}
	if err == nil && in.ProtoMajor == 2 {
		var acknowledgment []byte
		acknowledgment, err = httpConnectHTTP2Acknowledgment(requestMetadata(in))
		if err == nil {
			_, _ = metadata.Write(acknowledgment)
		}
	}
	s.mu.Lock()
	if s.requestProtocol != 0 && s.requestProtocol != in.ProtoMajor {
		err = errors.New("HTTP_CONNECT_REQUEST_PROTOCOL_CHANGED")
	}
	s.requestProtocol = in.ProtoMajor
	s.mu.Unlock()
	if err != nil {
		s.mu.Lock()
		if s.flowErr == nil {
			s.flowErr = err
		}
		s.flowIDs = nil
		s.mu.Unlock()
	}
	return in.WithContext(context.WithValue(in.Context(), httpConnectSourceKey{}, httpConnectRequest{source: s, metadata: metadata.Bytes()}))
}

// H2 has no HTTP/1 wire metadata digest. Bind each original handler's
// persisted request projection instead, then fold these fixed-size digests in
// the same owner order as RequestFlowIDs. Trailers are intentionally excluded:
// they are not present at admission. The source and exchange use the same
// existing private-header projection; no credential is added to diagnostics.
func httpConnectHTTP2Acknowledgment(request contracts.NetworkRequestMetadata) ([]byte, error) {
	parsed, err := url.Parse(request.URL)
	if err != nil || request.Method == "" || request.Protocol != "HTTP/2.0" {
		return nil, errors.New("HTTP_CONNECT_HTTP2_METADATA_INVALID")
	}
	headers := http.Header(exchangeHeaders(http.Header(request.Headers)))
	headers.Del("Host")
	metadata := struct {
		Method, RequestURI, Proto, Host, ContentLength string
		TransferEncoding                               []string
		Headers                                        http.Header
	}{request.Method, parsed.RequestURI(), request.Protocol, request.Host, request.ContentLength, append([]string(nil), request.TransferEncoding...), headers}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	acknowledgment := sha256.Sum256(raw)
	return acknowledgment[:], nil
}

func (s *httpConnectSource) facts(retirement tunnelHTTPRetirement) *httpConnectRequestFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	facts := &httpConnectRequestFacts{Producer: "go_http_connect_requests_v1", Authority: s.authority,
		RequestFlowIDs: append([]string{}, s.flowIDs...), AcknowledgedSHA256: hex.EncodeToString(s.acknowledgments.Sum(nil)),
		WireReadErrors: int64(len(s.readErrors))}
	if s.requestProtocol == 2 {
		facts.Producer = "go_http_connect_http2_requests_v2"
	}
	if s.flowErr != nil {
		facts.Error = s.flowErr.Error()
	}
	for _, err := range s.readErrors {
		// Match actual error objects propagated through the original TLS/HTTP
		// reader, never a timeout's text or a past deadline alone.
		owned := errors.Is(retirement.http1ReadInterruptErr, err) || errors.Is(retirement.http1IdleReadErr, err)
		if !owned && retirement.readInterruptDeadlineSet && retirement.readDeadlineWasClear && retirement.applicationHandoffBytes == 0 &&
			errors.Is(retirement.applicationHandoffErr, err) && errors.Is(err, os.ErrDeadlineExceeded) {
			owned = true
		}
		if owned {
			facts.OwnedWireReadErrors++
		}
	}
	return facts
}

type httpConnectSourceConn struct {
	net.Conn
	source *httpConnectSource
}

func (c *httpConnectSourceConn) Read(raw []byte) (int, error) {
	n, err := c.Conn.Read(raw)
	c.source.wire.Observe(raw[:n], err)
	if err != nil && err != io.EOF {
		c.source.mu.Lock()
		c.source.readErrors = append(c.source.readErrors, err)
		c.source.mu.Unlock()
	}
	return n, err
}
func (c *httpConnectSourceConn) Close() error {
	c.source.wire.BeforeLocalClose()
	return c.Conn.Close()
}

func (n *Netplane) connect(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	if _, present := r.Header[http.CanonicalHeaderKey(appProxyProtocolHeader)]; present {
		n.connectAppProxy(l, c, w, r)
		return
	}
	if _, present := r.Header[http.CanonicalHeaderKey(transparentProtocolHeader)]; present {
		if c.explicitProxy != nil {
			http.Error(w, "EXPLICIT_PROXY_STANDARD_CONNECT_REQUIRED", http.StatusBadRequest)
			return
		}
		n.connectTransparent(l, c, w, r)
		return
	}
	if !c.enterSource() {
		http.Error(w, "binding sealed", 503)
		return
	}
	defer c.leaveSource()
	host, port, e := net.SplitHostPort(r.Host)
	if e != nil || port == "" {
		http.Error(w, "CONNECT requires explicit host:port", 400)
		return
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", 500)
		return
	}
	raw, rw, e := h.Hijack()
	if e != nil {
		return
	}
	defer raw.Close()
	// Hijack's buffered reader still belongs to net/http: even a clean peer
	// EOF cancels the outer request context. The binding owns this socket
	// until the tunnel's protocol/drain owner has actually retired it.
	tunnelCtx, cancelTunnel := context.WithCancel(c.sourceContext)
	defer cancelTunnel()
	if _, e = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
		return
	}
	if e = rw.Flush(); e != nil {
		return
	}
	var tunnelTLS *tls.Conn
	tunnelID := store.ID("tunnel")
	if err := n.identifySource(c, tunnelID, ""); err != nil {
		c.recordSourceFailure(err)
		return
	}
	owner := &httpConnectSource{authority: r.Host, wire: vpntunnel.NewTCPStreamObserver(httpConnectWireProducer, true), acknowledgments: sha256.New()}
	defer func() {
		if owner.transport != nil {
			owner.transport.CloseIdleConnections()
		}
	}()
	protocol := "http"
	var tlsPreapplication *tlsPreapplicationFailure
	var clientHelloSeen bool
	var clientHelloSNI string
	var clientHelloSupportedVersions []uint16
	recordGap := func(reason string, cause error) {
		data := map[string]any{"reason": reason, "captureSourceId": tunnelID, "tunnelId": tunnelID, "protocol": protocol, "sessionId": c.binding.Info.SessionID, "bindingId": c.binding.Info.BindingID, "deviceId": l.deviceID, "generation": c.binding.Info.Revision, "connectAuthority": r.Host}
		if reason == "http_tunnel_tls_handshake_failed" && tlsPreapplication != nil {
			data["tlsPreapplication"] = tlsPreapplication
		}
		if cause != nil {
			data["error"] = cause.Error()
		}
		if clientHelloSeen {
			data["clientHelloSNI"] = clientHelloSNI
			data["clientHelloSupportedVersions"] = clientHelloSupportedVersions
		}
		if tunnelTLS != nil {
			state := tunnelTLS.ConnectionState()
			data["tlsVersion"] = state.Version
			data["tlsCipherSuite"] = state.CipherSuite
			data["tlsNegotiatedProtocol"] = state.NegotiatedProtocol
			data["tlsHandshakeComplete"] = state.HandshakeComplete
		}
		var err error
		if tlsPreapplication != nil && reason == "http_tunnel_tls_handshake_failed" {
			err = n.publishTLSPreapplicationGap(l.workspaceID, c.binding.Info, data)
		} else {
			err = n.DB.Append(context.Background(), l.workspaceID, "network.capture_gap", c.binding.Info.BindingID, data)
		}
		if err != nil {
			c.recordSourceFailure(err)
			c.cancelSource()
		}
	}
	source := net.Conn(&httpConnectSourceConn{Conn: &bufferedConn{Conn: raw, reader: rw.Reader}, source: owner})
	if e = source.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		recordGap("http_tunnel_protocol_deadline_failed", e)
		return
	}
	// CONNECT does not imply TLS. Peek through Hijack's existing reader so
	// pipelined bytes reach the selected protocol owner without being consumed.
	first, e := rw.Reader.Peek(1)
	if e != nil {
		// A peer EOF before the first byte leaves no inner request to decode.
		// No protocol handler or forwarding goroutine has been started.
		if e == io.EOF && rw.Reader.Buffered() == 0 && tunnelCtx.Err() == nil {
			if closeErr := raw.Close(); closeErr != nil {
				c.recordSourceFailure(errors.Join(errors.New("NETWORK_SOURCE_CLOSE_UNCONFIRMED"), closeErr))
				recordGap("http_tunnel_protocol_read_failed", closeErr)
				return
			}
			if err := n.DB.Append(context.Background(), l.workspaceID, "network.tunnel_closed", c.binding.Info.BindingID, map[string]any{
				"captureSourceId": tunnelID, "tunnelId": tunnelID,
				"sessionId": c.binding.Info.SessionID, "bindingId": c.binding.Info.BindingID,
				"deviceId": l.deviceID, "generation": c.binding.Info.Revision,
				"captureSourceRetired": true, "producersRetired": true,
				"reason": "http_connect_peer_eof_before_protocol",
			}); err != nil {
				c.recordSourceFailure(err)
				c.cancelSource()
			}
			return
		}
		recordGap("http_tunnel_protocol_read_failed", e)
		return
	}
	conn, scheme, useH2 := source, "http", false
	if first[0] == 0x16 { // TLS handshake record; crypto/tls validates the rest.
		upstreamTLS, err := n.upstreamRouteTLS(c, net.JoinHostPort(host, port))
		if err != nil {
			recordGap("http_tunnel_upstream_tls_configuration_failed", err)
			return
		}
		if upstreamTLS != nil {
			// This CONNECT owns one declared service endpoint. Its CA must not
			// change the binding transport used by other concurrent origins.
			owner.transport = c.binding.Transport.Clone()
			owner.transport.TLSClientConfig = upstreamTLS
		}
		leaf, err := l.CA.Leaf(host)
		if err != nil {
			recordGap("http_tunnel_certificate_unavailable", err)
			return
		}
		protocol = "tls"
		source = newTLSRecordBoundaryConn(source, tunnelID)
		tunnelTLS = tls.Server(source, &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{*leaf},
			NextProtos:   []string{"h2", "http/1.1"},
			GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				clientHelloSeen = true
				clientHelloSNI = hello.ServerName
				clientHelloSupportedVersions = append([]uint16(nil), hello.SupportedVersions...)
				// Observe the original hello without replacing configuration or
				// changing crypto/tls's certificate and handshake decisions.
				return nil, nil
			},
		})
		if tlsPreapplication, e = handshakeTLSBeforeHTTP(tunnelCtx, tunnelTLS, tunnelID); e != nil {
			recordGap("http_tunnel_tls_handshake_failed", e)
			return
		}
		conn, scheme, useH2 = newTLSApplicationConn(tunnelCtx, tunnelTLS, tlsCheckpointOwner(source)), "https", tunnelTLS.ConnectionState().NegotiatedProtocol == "h2"
	} else if !httpguts.ValidHeaderFieldName(string(first)) {
		// An HTTP method starts with a token character. net/http validates the
		// complete request; other tunnel protocols are never passed through.
		recordGap("http_tunnel_protocol_unsupported", nil)
		return
	}
	if e = conn.SetDeadline(time.Time{}); e != nil {
		recordGap("http_tunnel_protocol_deadline_failed", e)
		return
	}
	if scheme == "https" {
		if e = n.DB.Append(context.Background(), l.workspaceID, "network.tls_completed", c.binding.Info.BindingID, map[string]any{"level": "L3", "host": host, "notProofOfAppIdentity": true}); e != nil {
			c.recordSourceFailure(e)
			c.cancelSource()
			return
		}
	}
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		if !n.explicitProxyRequestAllowed(l, c) {
			http.Error(out, "explicit proxy scope is not admitted", http.StatusForbidden)
			return
		}
		if scheme == "http" && (in.ProtoMajor != 1 || strings.EqualFold(in.Header.Get("Upgrade"), "h2c")) {
			recordGap("http_tunnel_h2c_unsupported", nil)
			out.Header().Set("Connection", "close")
			out.Header().Set("X-Vilox-Error", "HTTP_TUNNEL_H2C_UNSUPPORTED")
			http.Error(out, "HTTP_TUNNEL_H2C_UNSUPPORTED", http.StatusHTTPVersionNotSupported)
			return
		}
		if in.ProtoMajor != 2 {
			in = owner.request(in)
		}
		in.URL.Scheme = scheme
		in.URL.Host = r.Host
		if in.Host == "" {
			in.Host = r.Host
		}
		if in.ProtoMajor == 2 {
			// Acknowledge the same canonical URL/authority that the existing
			// forwarding path will persist in this original exchange.
			in = owner.request(in)
		}
		n.forward(l, c, out, in)
	})
	httpContext := context.WithValue(tunnelCtx, tunnelHTTPInputOwnerKey{}, tunnelHTTPInputOwner{domainID: tunnelID})
	retirement := n.serveTunnelHTTP(c, httpContext, conn, handler, useH2)
	httpFacts, marshalErr := json.Marshal(retirement.facts())
	publicationErr := marshalErr
	if publicationErr == nil {
		receipt := tcpHostReceipt{NetworkTransportIdentity: store.NetworkTransportIdentity{
			WorkspaceID: l.workspaceID, SessionID: c.binding.Info.SessionID, BindingID: c.binding.Info.BindingID,
			DeviceID: c.binding.Info.DeviceID, Generation: c.binding.Info.Revision, OwnerScope: c.binding.Info.OwnerScope,
			OwnerID: c.binding.Info.OwnerID, AttemptID: c.binding.Info.AttemptID, TunnelID: tunnelID},
			Version: 2, Protocol: protocol, Wire: owner.wire.Snapshot(), TLSHandshakeComplete: tunnelTLS != nil && tunnelTLS.ConnectionState().HandshakeComplete,
			TLSRecordBoundaries: protocol == "tls", HTTPRetirement: httpFacts, Cancelled: tunnelCtx.Err() != nil,
			Connect: owner.facts(retirement)}
		receipt.WireReadErrors = receipt.Connect.WireReadErrors
		owner.mu.Lock()
		for _, readErr := range owner.readErrors {
			if errors.Is(retirement.http1ReadInterruptErr, readErr) {
				receipt.HTTP1ReadInterruptWireErrors++
			}
		}
		owner.mu.Unlock()
		receipt.DecodedRequests = int64(len(receipt.Connect.RequestFlowIDs))
		if retirement.actualCloseErr != nil {
			receipt.CloseError = retirement.actualCloseErr.Error()
		}
		publicationErr = n.publishTCPHostReceipt(c.binding.Info, receipt)
	}
	if publicationErr != nil {
		c.recordSourceFailure(errors.Join(errors.New("HTTP_CONNECT_RECEIPT_PUBLICATION_UNCONFIRMED"), publicationErr))
		recordGap("http_tunnel_receipt_unconfirmed", publicationErr)
	}
	if retirement.drainErr != nil {
		recordGap("http_tunnel_drain_failed", retirement.drainErr)
	}
	if retirement.actualCloseErr != nil {
		c.recordSourceFailure(errors.Join(errors.New("NETWORK_SOURCE_CLOSE_UNCONFIRMED"), retirement.actualCloseErr))
	}
	if retirement.sourceRetired() {
		// Keep the original gap above. Only a window starting after this exact
		// source's retirement can stop inheriting its failed protocol interval.
		if err := n.DB.Append(context.Background(), l.workspaceID, "network.tunnel_closed", c.binding.Info.BindingID, map[string]any{
			"captureSourceId": tunnelID, "tunnelId": tunnelID,
			"sessionId": c.binding.Info.SessionID, "bindingId": c.binding.Info.BindingID,
			"deviceId": l.deviceID, "generation": c.binding.Info.Revision,
			"captureSourceRetired": true, "producersRetired": true,
			"httpRetirement": retirement.facts(),
		}); err != nil {
			c.recordSourceFailure(err)
			c.cancelSource()
		}
	}
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

type oneListener struct {
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneListener) Accept() (net.Conn, error) {
	var c net.Conn
	l.once.Do(func() { c = l.conn })
	if c != nil {
		return &notifyConn{Conn: c, done: l.done}, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneListener) Close() error {
	e := l.conn.Close()
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return e
}
func (l *oneListener) Addr() net.Addr { return l.conn.LocalAddr() }

type notifyConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *notifyConn) Close() error {
	e := c.Conn.Close()
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			close(c.done)
		}
	})
	return e
}
func contentReader(b []byte, encoding string) (io.ReadCloser, error) {
	var r io.ReadCloser
	var e error
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return io.NopCloser(bytes.NewReader(b)), nil
	case "gzip":
		r, e = gzip.NewReader(bytes.NewReader(b))
	case "deflate":
		r, e = zlib.NewReader(bytes.NewReader(b))
		if e != nil {
			r = flate.NewReader(bytes.NewReader(b))
			e = nil
		}
	case "br":
		r = io.NopCloser(brotli.NewReader(bytes.NewReader(b)))
	default:
		return nil, errors.New("unsupported content encoding for rewrite")
	}
	if e != nil {
		return nil, e
	}
	return r, nil
}
func (n *Netplane) websocket(l *listener, c *boundConn, binding *runtimeBinding, w http.ResponseWriter, r *http.Request, response *http.Response, flowID string, capture *websocketCapture, delivered func()) (bool, error) {
	up, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		return false, errors.New("upgrade transport missing")
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		return false, errors.New("upgrade unavailable")
	}
	down, rw, e := tunnelHTTPHijack(r.Context(), h)
	if e != nil {
		return false, e
	}
	defer down.Close()
	defer up.Close()
	c.upgraded.Store(true)
	if _, e = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n"); e != nil {
		return false, e
	}
	if e = response.Header.Write(rw); e != nil {
		return false, e
	}
	if _, e = rw.WriteString("\r\n"); e != nil {
		return false, e
	}
	if e = rw.Flush(); e != nil {
		return false, e
	}
	delivered()
	done := make(chan error, 2)
	go func() { done <- n.pumpWS(l, flowID, "request", up, rw.Reader, capture) }()
	go func() { done <- n.pumpWS(l, flowID, "response", down, up, capture) }()
	finished := 0
	select {
	case e = <-done:
		finished++
	case <-r.Context().Done():
		e = r.Context().Err()
	case <-binding.ctx.Done():
		e = binding.ctx.Err()
	}
	complete := false
	if e == nil {
		// A received close frame must be forwarded before waiting for the
		// opposite peer's close; closing immediately would lose its receipt.
		timer := time.NewTimer(2 * time.Second)
		select {
		case e = <-done:
			finished++
			complete = e == nil && r.Context().Err() == nil && binding.ctx.Err() == nil
		case <-timer.C:
			e = errors.New("WEBSOCKET_CLOSE_UNCONFIRMED")
		case <-r.Context().Done():
			e = r.Context().Err()
		case <-binding.ctx.Done():
			e = binding.ctx.Err()
		}
		timer.Stop()
	}
	if complete {
		// Hijack transfers net/http's reader too. Bytes read past the peer's
		// terminal Close frame are not covered by the close handshake.
		tail, _ := rw.Reader.Peek(rw.Reader.Buffered())
		websocketTerminal(down, tail)
	}
	down.Close()
	up.Close()
	// Closing the two transport connections unblocks both pump readers. Their
	// terminal receipts are required before capture buffers can be released.
	for finished < 2 {
		<-done
		finished++
	}
	return complete, e
}
func (n *Netplane) pumpWS(l *listener, flowID, direction string, w io.Writer, r io.Reader, capture *websocketCapture) error {
	seq := 0
	for {
		header := make([]byte, 2)
		if _, e := io.ReadFull(r, header); e != nil {
			return e
		}
		length := uint64(header[1] & 127)
		extra := []byte{}
		if length == 126 {
			extra = make([]byte, 2)
		} else if length == 127 {
			extra = make([]byte, 8)
		}
		if len(extra) > 0 {
			if _, e := io.ReadFull(r, extra); e != nil {
				return e
			}
			if len(extra) == 2 {
				length = uint64(binary.BigEndian.Uint16(extra))
			} else {
				length = binary.BigEndian.Uint64(extra)
				if length>>63 != 0 {
					return errors.New("invalid websocket length")
				}
			}
		}
		key := []byte{}
		if header[1]&128 != 0 {
			key = make([]byte, 4)
			if _, e := io.ReadFull(r, key); e != nil {
				return e
			}
		}
		closeFrame := header[0]&15 == 8
		if closeFrame && (header[0] != 0x88 || header[1]&127 > 125 || length > 125 || length == 1 || (direction == "request") != (len(key) == 4)) {
			return errors.New("WEBSOCKET_CLOSE_INVALID")
		}
		wireHeader := append(append(header, extra...), key...)
		if count, e := w.Write(wireHeader); e != nil {
			return e
		} else if count != len(wireHeader) {
			return io.ErrShortWrite
		}
		var closePayload []byte
		payload := capture.beginFrame(length)
		chunk := make([]byte, 32<<10)
		for offset := uint64(0); offset < length; {
			size := min(uint64(len(chunk)), length-offset)
			part := chunk[:int(size)]
			if _, err := io.ReadFull(r, part); err != nil {
				return err
			}
			if count, err := w.Write(part); err != nil {
				return err
			} else if count != len(part) {
				return io.ErrShortWrite
			}
			if payload != nil || closeFrame {
				if len(key) == 4 {
					for i := range part {
						part[i] ^= key[(offset+uint64(i))%4]
					}
				}
				if payload != nil {
					// Capacity was reserved before the frame; this append cannot grow.
					payload.data = append(payload.data, part...)
				}
				if closeFrame {
					closePayload = append(closePayload, part...)
				}
			}
			offset += size
		}
		seq++
		frame := websocketFrame{Direction: direction, Seq: seq, Opcode: header[0] & 15, Fin: header[0]&128 != 0, RSV1: header[0]&64 != 0, RSV2: header[0]&32 != 0, RSV3: header[0]&16 != 0, Masked: len(key) == 4}
		capture.add(frame, payload)

		if closeFrame {
			if len(closePayload) >= 2 {
				code := binary.BigEndian.Uint16(closePayload[:2])
				validCode := code >= 1000 && code <= 1014 && code != 1004 && code != 1005 && code != 1006 || code >= 3000 && code <= 4999
				if !validCode || !utf8.Valid(closePayload[2:]) {
					return errors.New("WEBSOCKET_CLOSE_INVALID")
				}
			}
			return nil
		}
	}
}
