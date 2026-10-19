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
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/andybalholm/brotli"
	"golang.org/x/net/http2"
	"hash"
	"io"
	"net"
	"net/http"
	"strconv"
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
	n *Netplane
	l *listener
}

func (b *boundListener) Accept() (net.Conn, error) {
	for {
		c, e := b.Listener.Accept()
		if e != nil {
			return nil, e
		}
		host, _, e := net.SplitHostPort(c.RemoteAddr().String())
		if e != nil || host != b.l.session.SourceAddress {
			c.Close()
			continue
		}
		b.n.mu.Lock()
		current := b.l.current
		if current == nil || len(b.l.conns) >= 128 {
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
	reader    io.Reader
	hash      hash.Hash
	prefix    bytes.Buffer
	total     int64
	limit     int
	truncated bool
}

const maxCapturedBody = 32 << 20

func newCapture(r io.Reader) *capture {
	return &capture{reader: r, hash: sha256.New(), limit: maxCapturedBody}
}
func (c *capture) Read(b []byte) (int, error) {
	n, e := c.reader.Read(b)
	if n > 0 {
		c.hash.Write(b[:n])
		c.total += int64(n)
		keep := c.limit - c.prefix.Len()
		if keep > n {
			keep = n
		}
		if keep > 0 {
			c.prefix.Write(b[:keep])
		}
		c.truncated = c.total > int64(c.limit)
	}
	return n, e
}
func (c *capture) digest() string { return hex.EncodeToString(c.hash.Sum(nil)) }

type websocketFrame struct {
	Direction string `json:"direction"`
	Seq       int    `json:"seq"`
	Opcode    byte   `json:"opcode"`
	Masked    bool   `json:"masked"`
	Payload   string `json:"payloadBase64"`
}

type websocketCapture struct {
	mu        sync.Mutex
	frames    []websocketFrame
	bytes     int
	truncated bool
}

func (c *websocketCapture) add(frame websocketFrame, payload []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return
	}
	if c.bytes+len(payload) > maxCapturedBody {
		c.truncated = true
		return
	}
	frame.Payload = base64.StdEncoding.EncodeToString(payload)
	c.frames = append(c.frames, frame)
	c.bytes += len(payload)
}

func (c *websocketCapture) snapshot() ([]websocketFrame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]websocketFrame(nil), c.frames...), c.truncated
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
func (n *Netplane) handle(l *listener, w http.ResponseWriter, r *http.Request) {
	c, ok := r.Context().Value(boundKey{}).(*boundConn)
	if !ok {
		http.Error(w, "missing connection ownership", 500)
		return
	}
	if l.auth != "" {
		value := r.Header.Get("Proxy-Authorization")
		expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("vilox:"+l.auth))
		if !authEqual(value, expected) {
			w.Header().Set("Proxy-Authenticate", `Basic realm="Vilox"`)
			http.Error(w, "proxy authentication required", 407)
			return
		}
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
	n.DB.Append(context.Background(), l.session.WorkspaceID, "network.tls_completed", c.binding.Info.BindingID, map[string]any{"level": "L3", "host": host, "notProofOfAppIdentity": true})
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
func (n *Netplane) forward(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	if !c.binding.enter() {
		http.Error(w, "binding sealed", 503)
		return
	}
	defer c.binding.Active.Add(-1)
	c.active.Add(1)
	defer c.active.Add(-1)
	binding := c.binding
	select {
	case <-binding.Ready:
	case <-r.Context().Done():
		return
	case <-binding.ctx.Done():
		http.Error(w, "binding sealed", 503)
		return
	}
	ctx, cancel := context.WithCancel(binding.ctx)
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	defer cancel()
	pc, privacyErr := n.Evidence.PrivacyContext(ctx, l.session.WorkspaceID)
	if privacyErr != nil {
		if err := n.DB.Append(context.Background(), l.session.WorkspaceID, "network.capture_blocked", binding.Info.BindingID, map[string]any{"reason": "workspace_privacy_unavailable"}); err != nil {
			binding.stop()
		}
		http.Error(w, "workspace privacy unavailable", http.StatusServiceUnavailable)
		return
	}
	flow := contracts.Flow{FlowID: store.ID("flow"), BindingID: binding.Info.BindingID, DeviceID: l.session.DeviceID, Method: r.Method, URL: string(pc.Redact([]byte(r.URL.String()))), SourceLevel: "L2", At: store.Now(), Protocol: r.Proto, MockSetID: binding.Info.MockSetID, MockRevision: binding.Info.MockRevision, RequestHeaders: headerMap(pc, r.Header)}
	flow.RequestContentType = r.Header.Get("Content-Type")
	flow.RequestContentEncoding = r.Header.Get("Content-Encoding")
	flow.Grpc = strings.HasPrefix(strings.ToLower(flow.RequestContentType), "application/grpc") || strings.Contains(strings.ToLower(r.URL.Path), "/grpc")
	if r.TLS != nil || r.URL.Scheme == "https" {
		flow.SourceLevel = "L3"
	}
	if token := r.Header.Get("X-VILOX-Attempt"); token != "" {
		flow.AppIdentity = "unverified_token"
	}
	r.Header.Del("X-VILOX-Attempt")
	reqCap := newCapture(r.Body)
	responseEncoding := ""
	var respCap *capture
	var response *http.Response
	var e error
	var wsCapture *websocketCapture
	defer func() {
		flow.RequestHash = reqCap.digest()
		flow.RequestSize = strconv.FormatInt(reqCap.total, 10)
		flow.Truncated = reqCap.truncated
		if reqCap.prefix.Len() > 0 {
			item, e := n.Evidence.Put(context.Background(), l.session.WorkspaceID, "request_body", reqCap.prefix.Bytes(), true, "unmasked")
			if e == nil {
				flow.RequestBodyRef = item.EvidenceID
			} else {
				flow.Incomplete = true
			}
		}
		if respCap != nil {
			flow.ResponseHash = respCap.digest()
			flow.ResponseSize = strconv.FormatInt(respCap.total, 10)
			flow.Truncated = flow.Truncated || respCap.truncated
			if respCap.prefix.Len() > 0 {
				item, e := n.Evidence.Put(context.Background(), l.session.WorkspaceID, "response_body", respCap.prefix.Bytes(), true, "unmasked")
				if e == nil {
					flow.ResponseBodyRef = item.EvidenceID
				} else {
					flow.Incomplete = true
				}
			}
		}
		if response != nil {
			flow.ResponseTrailers = trailerMap(pc, response.Trailer)
			if flow.Grpc {
				flow.GrpcStatus = response.Trailer.Get("Grpc-Status")
				flow.GrpcStatusMessage = response.Trailer.Get("Grpc-Message")
			}
		}
		if wsCapture != nil {
			frames, truncated := wsCapture.snapshot()
			flow.WebsocketFrameCount = int64(len(frames))
			flow.Incomplete = flow.Incomplete || truncated
			if len(frames) > 0 {
				if encoded, err := json.Marshal(map[string]any{"version": 1, "frames": frames, "truncated": truncated}); err == nil {
					if item, err := n.Evidence.Put(context.Background(), l.session.WorkspaceID, "websocket_frames", encoded, true, "unmasked"); err == nil {
						flow.WebsocketFramesRef = item.EvidenceID
					} else {
						flow.Incomplete = true
					}
				}
			}
		}
		if !reqCap.truncated && reqCap.total > 0 {
			if decoded, err := decodeBody(reqCap.prefix.Bytes(), r.Header.Get("Content-Encoding")); err == nil {
				if item, err := n.Evidence.Put(context.Background(), l.session.WorkspaceID, "decoded_request_body", decoded, true, "unmasked"); err == nil {
					flow.RequestDecodedBodyRef = item.EvidenceID
				}
			}
		}
		if respCap != nil && !respCap.truncated && respCap.total > 0 {
			if decoded, err := decodeBody(respCap.prefix.Bytes(), responseEncoding); err == nil {
				if item, err := n.Evidence.Put(context.Background(), l.session.WorkspaceID, "decoded_response_body", decoded, true, "unmasked"); err == nil {
					flow.ResponseDecodedBodyRef = item.EvidenceID
				}
			}
		}
		flow.RequestTrailers = trailerMap(pc, r.Trailer)
		if ctx.Err() != nil {
			flow.Incomplete = true
			flow.Error = "terminated_by_switch_or_disconnect"
		}
		if err := n.persistFlow(l.session.WorkspaceID, flow); err != nil {
			binding.stop()
		}
	}()
	rule := selectRule(binding.Rules, r)
	if rule != nil {
		flow.RuleID = rule.ID
		flow.SourceLevel = "L4"
		if rule.DelayMs > 0 {
			select {
			case <-time.After(time.Duration(rule.DelayMs) * time.Millisecond):
			case <-ctx.Done():
				flow.Incomplete = true
				return
			}
		}
		if rule.Action == "error" {
			flow.Status = 502
			flow.Error = "injected_error"
			w.Header().Set("X-VILOX-Error", "injected_error")
			http.Error(w, "Vilox injected network error", 502)
			return
		}
		if rule.Action == "mock" {
			if _, e := io.Copy(io.Discard, reqCap); e != nil {
				flow.Incomplete = true
			}
			for k, v := range rule.Headers {
				w.Header().Set(k, v)
			}
			body, bodyErr := mockBody(ctx, *rule)
			if bodyErr != nil {
				flow.Status = 502
				flow.Error = "typed_mock_invalid"
				w.Header().Set("X-VILOX-Error", flow.Error)
				http.Error(w, "Vilox typed mock rejected", 502)
				return
			}
			if rule.GRPC {
				flow.Grpc = true
				if w.Header().Get("Content-Type") == "" {
					w.Header().Set("Content-Type", "application/grpc+proto")
				}
				w.Header().Add("Trailer", "Grpc-Status")
				w.Header().Set(http.TrailerPrefix+"Grpc-Status", "0")
			}
			flow.ResponseContentType = w.Header().Get("Content-Type")
			flow.ResponseContentEncoding = w.Header().Get("Content-Encoding")
			flow.ResponseHeaders = headerMap(pc, w.Header())
			flow.Status = int64(rule.Status)
			w.WriteHeader(rule.Status)
			respCap = newCapture(bytes.NewReader(body))
			flow.ResponseSize = strconv.Itoa(len(body))
			if rule.GRPC {
				flow.GrpcFrameCount = grpcFrameCount(body)
				flow.GrpcStatus = "0"
				flow.ResponseTrailers = map[string]string{"Grpc-Status": "0"}
			}
			if _, e := io.Copy(w, respCap); e != nil {
				flow.Incomplete = true
			}
			return
		}
	}
	outgoing := r.Clone(ctx)
	outgoing.RequestURI = ""
	outgoing.URL.Scheme = r.URL.Scheme
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = "http"
	}
	if outgoing.URL.Scheme != "http" && outgoing.URL.Scheme != "https" {
		flow.Error = "unsupported_scheme"
		http.Error(w, "unsupported upstream scheme", 400)
		return
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Header = r.Header.Clone()
	ws := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	removeHop(outgoing.Header)
	if ws {
		outgoing.Header.Set("Connection", "Upgrade")
		outgoing.Header.Set("Upgrade", "websocket")
	}
	if r.Body != nil {
		outgoing.Body = io.NopCloser(reqCap)
	}
	outgoing.GetBody = nil
	if rule != nil && rule.Action == "patch" && rule.Direction == "request" {
		original, readErr := io.ReadAll(io.LimitReader(reqCap, 32<<20+1))
		if readErr != nil {
			flow.Incomplete = true
			http.Error(w, "request body incomplete", 502)
			return
		}
		if len(original) > 32<<20 {
			if rule.OnError == "passThrough" {
				outgoing.Body = io.NopCloser(io.MultiReader(bytes.NewReader(original), reqCap))
			} else {
				flow.Error = "request_patch_budget"
				http.Error(w, "Vilox request rewrite budget exceeded", 502)
				return
			}
		} else {
			patched, patchErr := patchBody(ctx, *rule, original, r.Header.Get("Content-Encoding"), r.Header.Get("Grpc-Encoding"))
			if patchErr != nil {
				if rule.OnError != "passThrough" {
					flow.Error = "request_patch_failed"
					http.Error(w, "Vilox request rewrite rejected", 502)
					return
				}
				patched = original
			} else {
				outgoing.Header.Del("Content-Encoding")
			}
			outgoing.Body = io.NopCloser(bytes.NewReader(patched))
			outgoing.ContentLength = int64(len(patched))
			outgoing.Header.Del("Content-Length")
			outgoing.GetBody = nil
		}
	}
	response, e = binding.Transport.RoundTrip(outgoing)
	if e != nil {
		flow.Status = 502
		flow.Error = "upstream_error"
		w.Header().Set("X-VILOX-Error", "upstream_error")
		http.Error(w, "Vilox upstream unavailable", 502)
		return
	}
	defer response.Body.Close()
	flow.Status = int64(response.StatusCode)
	flow.ResponseHeaders = headerMap(pc, response.Header)
	responseEncoding = response.Header.Get("Content-Encoding")
	flow.ResponseContentType = response.Header.Get("Content-Type")
	flow.ResponseContentEncoding = responseEncoding
	flow.Grpc = flow.Grpc || strings.HasPrefix(strings.ToLower(flow.ResponseContentType), "application/grpc")
	if ws && response.StatusCode == 101 {
		wsCapture = &websocketCapture{}
		if e = n.websocket(l, c, w, r, response, flow.FlowID, wsCapture); e != nil {
			flow.Incomplete = true
			flow.Error = "websocket_incomplete"
		}
		return
	}
	headers := response.Header.Clone()
	removeHop(headers)
	for k, vs := range headers {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	respCap = newCapture(response.Body)
	for k := range response.Trailer {
		w.Header().Add("Trailer", k)
	}
	if len(response.Trailer) > 0 {
		w.Header().Del("Content-Length")
	}
	defer func() {
		for k, vs := range response.Trailer {
			for _, v := range vs {
				w.Header().Add(http.TrailerPrefix+k, v)
			}
		}
	}()
	if rule != nil && rule.Action == "patch" && rule.Direction != "request" {
		body, e := io.ReadAll(io.LimitReader(respCap, 32<<20+1))
		if e == nil && len(body) > 32<<20 {
			if rule.OnError == "passThrough" {
				w.WriteHeader(response.StatusCode)
				_, writeErr := io.Copy(w, io.MultiReader(bytes.NewReader(body), respCap))
				if writeErr != nil {
					flow.Incomplete = true
				}
				return
			}
			_, _ = io.Copy(io.Discard, respCap)
			e = errors.New("patch body exceeds rewrite limit")
		}

		original := body
		if e == nil {
			body, e = decodeBody(body, response.Header.Get("Content-Encoding"))
		}
		if e == nil && rule.GRPC {
			body, e = DecodeUnary(body, response.Header.Get("Grpc-Encoding"))
		}
		if e == nil {
			var schemas *Schemas
			schemas, e = CompileProto(ctx, rule.SchemaSources, rule.SchemaRoots)
			if e == nil {
				body, e = schemas.Patch(rule.MessageType, body, rule.Patches)
			}
		}
		if e == nil && rule.GRPC {
			body, e = EncodeUnary(body, response.Header.Get("Grpc-Encoding"))
		}
		if e != nil {
			if rule.OnError == "passThrough" {
				body = original
			} else {
				flow.Status = 502
				flow.Error = "typed_patch_failed"
				w.Header().Set("X-VILOX-Error", "typed_patch_failed")
				http.Error(w, "Vilox typed patch rejected", 502)
				return
			}
		} else {
			w.Header().Del("Content-Encoding")
			w.Header().Del("Content-Length")
			if len(response.Trailer) == 0 {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			}
		}
		w.WriteHeader(response.StatusCode)
		if _, e = w.Write(body); e != nil {
			flow.Incomplete = true
		}
		return
	}
	w.WriteHeader(response.StatusCode)
	if _, e = io.Copy(w, respCap); e != nil {
		flow.Incomplete = true
	}
	if flow.Grpc {
		flow.GrpcFrameCount = grpcFrameCount(respCap.prefix.Bytes())
		flow.GrpcStatus = response.Trailer.Get("Grpc-Status")
		flow.GrpcStatusMessage = response.Trailer.Get("Grpc-Message")
	}
}
func decodeBody(b []byte, encoding string) ([]byte, error) {
	var r io.ReadCloser
	var e error
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return b, nil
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
	defer r.Close()
	out, e := io.ReadAll(io.LimitReader(r, 32<<20+1))
	if len(out) > 32<<20 {
		return nil, errors.New("decoded body exceeds limit")
	}
	return out, e
}
func (n *Netplane) websocket(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request, response *http.Response, flowID string, capture *websocketCapture) error {
	up, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		return errors.New("upgrade transport missing")
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		return errors.New("upgrade unavailable")
	}
	down, rw, e := h.Hijack()
	if e != nil {
		return e
	}
	defer down.Close()
	defer up.Close()
	c.upgraded.Store(true)
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\n")
	for k, vs := range response.Header {
		for _, v := range vs {
			fmt.Fprintf(rw, "%s: %s\r\n", k, v)
		}
	}
	rw.WriteString("\r\n")
	if e = rw.Flush(); e != nil {
		return e
	}
	done := make(chan error, 2)
	go func() { done <- n.pumpWS(l, flowID, "request", up, rw.Reader, capture) }()
	go func() { done <- n.pumpWS(l, flowID, "response", down, up, capture) }()
	e = <-done
	down.Close()
	up.Close()
	<-done
	return e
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
		if length > 32<<20 {
			return errors.New("websocket frame exceeds capture budget")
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
		payload := make([]byte, length)
		if _, e := io.ReadFull(r, payload); e != nil {
			return e
		}
		if _, e := w.Write(payload); e != nil {
			return e
		}
		seq++
		evidencePayload := append([]byte(nil), payload...)
		if len(key) == 4 {
			for i := range evidencePayload {
				evidencePayload[i] ^= key[i%4]
			}
		}
		capture.add(websocketFrame{Direction: direction, Seq: seq, Opcode: header[0] & 15, Masked: len(key) == 4}, evidencePayload)
		if e := n.DB.Append(context.Background(), l.session.WorkspaceID, "network.websocket_frame", flowID, map[string]any{"direction": direction, "seq": seq, "opcode": header[0] & 15, "length": strconv.FormatUint(length, 10), "payloadRetained": true}); e != nil {
			return e
		}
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
	gap := contracts.Flow{FlowID: flow.FlowID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, Method: flow.Method, URL: "", SourceLevel: flow.SourceLevel, At: flow.At, Protocol: flow.Protocol, MockSetID: flow.MockSetID, MockRevision: flow.MockRevision, Incomplete: true, Error: "workspace_privacy_unavailable_or_changed"}
	if saveErr := n.DB.Put(ctx, "flow", gap.FlowID, workspace, gap); saveErr != nil {
		return saveErr
	}
	return err
}
