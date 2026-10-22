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
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/andybalholm/brotli"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/http2"
	"hash"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type boundKey struct{}
type boundConn struct {
	net.Conn
	binding  *runtimeBinding
	active   atomic.Int64
	upgraded atomic.Bool
	mu       sync.Mutex
	h2       net.Conn
	writeMu  sync.Mutex
}

func (c *boundConn) Read(b []byte) (int, error) {
	select {
	case <-c.binding.Ready:
		return c.Conn.Read(b)
	case <-c.binding.ctx.Done():
		return 0, io.EOF
	}
}
func (c *boundConn) goAway() {
	c.mu.Lock()
	h := c.h2
	c.mu.Unlock()
	if h == nil {
		return
	}
	locked := h.(*writeConn)
	locked.mu.Lock()
	defer locked.mu.Unlock()
	_ = http2.NewFramer(h.(*writeConn).Conn, nil).WriteGoAway(0x7fffffff, http2.ErrCodeNo, nil)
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
		bc := &boundConn{Conn: c, binding: current}
		b.l.conns[bc] = true
		b.n.mu.Unlock()
		return bc, nil
	}
}

type capture struct {
	reader          io.Reader
	hash            hash.Hash
	prefix          captureBuffer
	total           int64
	limit           int
	truncated       bool
	memoryExhausted bool
	live            func([]byte)
}

const maxCapturedBody = contracts.MaxCapturedBodyBytes

func newCapture(r io.Reader, memory *captureMemory, workspace string) *capture {
	return &capture{reader: r, hash: sha256.New(), limit: maxCapturedBody, prefix: captureBuffer{pool: memory, workspace: workspace}}
}
func (c *capture) Read(b []byte) (int, error) {
	n, e := c.reader.Read(b)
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
	return n, e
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

func trailerMap(pc *privacy.Context, h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	return headerMap(pc, h)
}

// ruleMatch applies the most specific matching rule. This makes a broad
// fallback safe to place before or after a narrow request and keeps equal
// specificity deterministic by retaining declaration order.
func ruleMatch(rule Rule, r *http.Request) (bool, int) {
	host := r.URL.Hostname()
	if host == "" {
		host = r.Host
	}
	if rule.Method != "" && !strings.EqualFold(rule.Method, r.Method) {
		return false, 0
	}
	if rule.Host != "" && !strings.EqualFold(rule.Host, host) {
		return false, 0
	}
	if rule.Path != "" && rule.Path != r.URL.Path {
		return false, 0
	}
	for key, expected := range rule.RequestHeaders {
		if r.Header.Get(key) != expected {
			return false, 0
		}
	}
	for key, expected := range rule.Query {
		if r.URL.Query().Get(key) != expected {
			return false, 0
		}
	}
	score := 0
	if rule.Method != "" {
		score += 4
	}
	if rule.Host != "" {
		score += 4
	}
	if rule.Path != "" {
		score += 4
	}
	score += len(rule.RequestHeaders) * 2
	score += len(rule.Query) * 2
	return true, score
}

func selectRule(rules []Rule, r *http.Request) *Rule {
	var selected *Rule
	best := -1
	for i := range rules {
		matched, score := ruleMatch(rules[i], r)
		if matched && score > best {
			selected = &rules[i]
			best = score
		}
	}
	return selected
}
func headerMap(pc *privacy.Context, h http.Header) map[string]string {
	out := map[string]string{}
	for k, vs := range h {
		out[k] = pc.Header(k, strings.Join(vs, ", "))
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
	r.Header.Del("Proxy-Authorization")
	if r.Method == http.MethodConnect {
		n.connect(l, c, w, r)
		return
	}
	n.forward(l, c, w, r)
}
func (n *Netplane) connect(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	if !c.binding.enter() {
		http.Error(w, "binding sealed", 503)
		return
	}
	defer c.binding.Active.Add(-1)
	host, port, e := net.SplitHostPort(r.Host)
	if e != nil || port == "" {
		http.Error(w, "CONNECT requires explicit host:port", 400)
		return
	}
	leaf, e := l.CA.Leaf(host)
	if e != nil {
		http.Error(w, "certificate unavailable", 502)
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
	defer func() { raw.Close(); n.mu.Lock(); delete(l.conns, c); n.mu.Unlock() }()
	if _, e = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
		return
	}
	if e = rw.Flush(); e != nil {
		return
	}
	source := net.Conn(&bufferedConn{Conn: raw, reader: rw.Reader})
	tlsConn := tls.Server(source, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*leaf}, NextProtos: []string{"h2", "http/1.1"}})
	tlsConn.SetDeadline(time.Now().Add(10 * time.Second))
	if e = tlsConn.HandshakeContext(r.Context()); e != nil {
		return
	}
	tlsConn.SetDeadline(time.Time{})
	c.active.Add(1)
	defer c.active.Add(-1)
	n.DB.Append(context.Background(), l.workspaceID, "network.tls_completed", c.binding.Info.BindingID, map[string]any{"level": "L3", "host": host, "notProofOfAppIdentity": true})
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		in.URL.Scheme = "https"
		in.URL.Host = r.Host
		if in.Host == "" {
			in.Host = r.Host
		}
		n.forward(l, c, out, in)
	})
	if tlsConn.ConnectionState().NegotiatedProtocol == "h2" {
		locked := &writeConn{Conn: tlsConn}
		c.mu.Lock()
		c.h2 = locked
		c.mu.Unlock()
		h2 := http2.Server{MaxConcurrentStreams: 32, MaxReadFrameSize: 1 << 20}
		h2.ServeConn(locked, &http2.ServeConnOpts{Context: r.Context(), Handler: handler})
		return
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	_ = server.Serve(&oneListener{conn: tlsConn, done: make(chan struct{})})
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
func decodeBody(b []byte, encoding string) ([]byte, error) {
	if encoding == "" || encoding == "identity" {
		return b, nil
	}
	r, e := contentReader(b, encoding)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	out, e := io.ReadAll(io.LimitReader(r, maxCapturedBody+1))
	if len(out) > maxCapturedBody {
		return nil, errors.New("decoded body exceeds limit")
	}
	return out, e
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
func (n *Netplane) websocket(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request, response *http.Response, flowID string, capture *websocketCapture, delivered func()) (bool, error) {
	up, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		return false, errors.New("upgrade transport missing")
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		return false, errors.New("upgrade unavailable")
	}
	down, rw, e := h.Hijack()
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
	case <-c.binding.ctx.Done():
		e = c.binding.ctx.Err()
	}
	complete := false
	if e == nil {
		// A received close frame must be forwarded before waiting for the
		// opposite peer's close; closing immediately would lose its receipt.
		timer := time.NewTimer(2 * time.Second)
		select {
		case e = <-done:
			finished++
			complete = e == nil && r.Context().Err() == nil && c.binding.ctx.Err() == nil
		case <-timer.C:
			e = errors.New("WEBSOCKET_CLOSE_UNCONFIRMED")
		case <-r.Context().Done():
			e = r.Context().Err()
		case <-c.binding.ctx.Done():
			e = c.binding.ctx.Err()
		}
		timer.Stop()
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
		if _, e := w.Write(append(append(header, extra...), key...)); e != nil {
			return e
		}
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
			if payload != nil {
				if len(key) == 4 {
					for i := range part {
						part[i] ^= key[(offset+uint64(i))%4]
					}
				}
				// Capacity was reserved before the frame; this append cannot grow.
				payload.data = append(payload.data, part...)
			}
			offset += size
		}
		seq++
		frame := websocketFrame{Direction: direction, Seq: seq, Opcode: header[0] & 15, Fin: header[0]&128 != 0, RSV1: header[0]&64 != 0, RSV2: header[0]&32 != 0, RSV3: header[0]&16 != 0, Masked: len(key) == 4}
		capture.add(frame, payload)

		if header[0]&15 == 8 {
			return nil
		}
	}
}

// Capture uses a fresh workspace context at both admission and persistence.
// The revision guard prevents a policy update from racing the recorded headers.
func (n *Netplane) persistFlow(workspace string, flow contracts.Flow) error {
	ctx := context.Background()
	var project contracts.Workspace
	revision, err := n.DB.Get(ctx, "workspace", workspace, &project)
	if err == nil {
		var pc *privacy.Context
		pc, err = n.Privacy.ForWorkspace(project)
		if err == nil {
			for name, value := range flow.RequestHeaders {
				flow.RequestHeaders[name] = pc.Header(name, value)
			}
			for name, value := range flow.ResponseHeaders {
				flow.ResponseHeaders[name] = pc.Header(name, value)
			}
			encoded, marshalErr := json.Marshal(pc.RedactValue(flow))
			if marshalErr == nil {
				marshalErr = json.Unmarshal(encoded, &flow)
			}
			if marshalErr == nil {
				err = n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "flow", ID: flow.FlowID, Workspace: workspace, Value: flow}}, "flow.updated", flow.FlowID, nil)
			} else {
				err = marshalErr
			}
		}
	}
	if err == nil {
		return nil
	}
	// Do not retain request metadata under an unknown policy. Keep a literal gap
	// fact so network checks cannot mistake a dropped capture for a clean run.
	gap := contracts.Flow{FlowID: flow.FlowID, SessionID: flow.SessionID, Generation: flow.Generation, StreamEvidenceRefs: flow.StreamEvidenceRefs, StreamChunkCount: flow.StreamChunkCount, BindingID: flow.BindingID, DeviceID: flow.DeviceID, Method: flow.Method, URL: "", SourceLevel: flow.SourceLevel, At: flow.At, Protocol: flow.Protocol, MockSetID: flow.MockSetID, MockRevision: flow.MockRevision, Lifecycle: flow.Lifecycle, Incomplete: true, Error: "workspace_privacy_unavailable_or_changed"}
	if saveErr := n.DB.Put(ctx, "flow", gap.FlowID, workspace, gap); saveErr != nil {
		return saveErr
	}
	return err
}
