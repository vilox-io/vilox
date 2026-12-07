package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
)

const captureBodyLimit = 1 << 20

func (n *Netplane) serveCapture(ep *captureEndpoint, w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
		port = ""
	}
	if isCAMagicHost(host) {
		serveCaptureCA(ep, w, r)
		return
	}
	if port == "" {
		port = "80"
		if r.Method == http.MethodConnect {
			port = "443"
		}
	}
	if r.Method != http.MethodConnect {
		if r.URL.Scheme == "" {
			r.URL.Scheme = "http"
		}
		if r.URL.Host == "" {
			r.URL.Host = r.Host
		}
		if !n.captureHost(ep, host, port) {
			n.forwardUncaptured(w, r, "http", ep)
			return
		}
		n.forwardCapture(w, r, "http", ep)
		return
	}
	n.connectCapture(ep, w, r, host, port)
}

const caMagicHost = "vilox.ca"

func isCAMagicHost(host string) bool {
	return strings.EqualFold(strings.TrimSuffix(host, "."), caMagicHost)
}

func serveCaptureCA(ep *captureEndpoint, w http.ResponseWriter, r *http.Request) {
	ca := ep.ca
	if ca == nil || ca.Cert == nil || len(ca.Cert.Raw) == 0 {
		http.Error(w, "CA unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="vilox-ca.crt"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(ca.Cert.Raw)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ca.Cert.Raw)
}

func (n *Netplane) connectCapture(ep *captureEndpoint, w http.ResponseWriter, r *http.Request, host, port string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	ep.trackConn(raw)
	defer ep.forgetConn(raw)
	defer raw.Close()
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	// Hijacking ends the CONNECT request while the tunnel remains owned by this
	// connection. net/http cancels the request context when the handler returns,
	// so carrying that context into the tunnel aborts the TLS handshake and then
	// resets clients before capture even starts.
	n.tunnelCapture(ep, &bufferedConn{Conn: raw, reader: rw.Reader}, r.Host, host, port, context.Background())
}

// tunnelCapture carries one negotiated CONNECT tunnel through capture or
// passthrough. It is the single implementation behind both entry points: an
// HTTP CONNECT request and a SOCKS5 CONNECT handshake. Uncaptured hosts relay
// raw; captured hosts serve plain HTTP when the client does not open TLS, and
// are MITM'd when the first byte is a TLS handshake.
func (n *Netplane) tunnelCapture(ep *captureEndpoint, conn *bufferedConn, target, host, port string, ctx context.Context) {
	if !n.captureHost(ep, host, port) {
		_ = passthrough(ctx, conn, target)
		return
	}
	first, err := conn.reader.Peek(1)
	if err != nil {
		slog.Warn("Capture TLS peek failed", "host", host, "stage", "peek", "error", err)
		return
	}
	if first[0] != 0x16 {
		handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			in.URL.Scheme = "http"
			in.URL.Host = target
			n.forwardCapture(out, in, "http", ep)
		})
		serveOneConn(conn, handler)
		return
	}
	leaf, err := ep.ca.Leaf(host)
	if err != nil {
		slog.Warn("Capture TLS leaf failed", "host", host, "stage", "leaf", "error", err)
		return
	}
	tunnel := tls.Server(conn, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{*leaf},
		NextProtos:   []string{"h2", "http/1.1"},
	})
	if err := tunnel.HandshakeContext(ctx); err != nil {
		slog.Warn("Capture TLS handshake failed", "host", host, "stage", "handshake", "error", err)
		return
	}
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		in.URL.Scheme = "https"
		in.URL.Host = target
		n.forwardCapture(out, in, "https", ep)
	})
	if tunnel.ConnectionState().NegotiatedProtocol == "h2" {
		var server http2.Server
		server.ServeConn(tunnel, &http2.ServeConnOpts{Handler: handler})
		return
	}
	serveOneConn(tunnel, handler)
}

func (n *Netplane) forwardUncaptured(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint) {
	workspace := ep.workspace
	if webSocketUpgrade(r) {
		n.tunnelWebSocket(w, r, scheme, nil, nil, time.Now(), nil, n.captureEnvironment(workspace))
		return
	}
	outgoing := r.Clone(r.Context())
	outgoing.RequestURI = ""
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = scheme
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Host = outgoing.URL.Host
	removeRequestHop(outgoing.Header, r.Header)
	tlsConfig, err := upstreamTLSClientConfig(n.captureEnvironment(workspace))
	if err != nil {
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		return
	}
	transport := upstreamTransport(tlsConfig)
	defer transport.CloseIdleConnections()
	response, err := transport.RoundTrip(outgoing)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer response.Body.Close()
	headers := response.Header.Clone()
	removeHop(headers)
	for name, values := range headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func serveOneConn(conn net.Conn, handler http.Handler) {
	done := make(chan struct{})
	listener := &oneListener{conn: conn, done: done}
	server := &http.Server{Handler: handler}
	_ = server.Serve(listener)
}

func (n *Netplane) captureHost(ep *captureEndpoint, host, port string) bool {
	var deviceIDs []string
	n.capture.mu.Lock()
	if ep != nil {
		deviceIDs = make([]string, 0, len(ep.devices))
		for deviceID := range ep.devices {
			deviceIDs = append(deviceIDs, deviceID)
		}
	}
	var hosts []string
	var environment *networkEnvironment
	if state := n.capture.workspaces[ep.workspace]; state != nil {
		hosts = append([]string(nil), state.hosts...)
		environment = state.environment
	}
	mockHosts := mockHostsForDevices(n.capture, ep.workspace, deviceIDs)
	n.capture.mu.Unlock()
	if ep.port == MacProxyPort {
		patterns := hosts
		if environment != nil {
			for name := range environment.hosts {
				patterns = append(patterns, name)
			}
		}
		patterns = append(patterns, mockHosts...)
		return captureHostMatches(host, port, patterns)
	}
	if len(hosts) == 0 && len(mockHosts) == 0 {
		return true
	}
	hosts = append(hosts, mockHosts...)
	return captureHostMatches(host, port, hosts)
}

// mockHostsForDevices collects the hosts declared by the mock rules active on
// the given devices, plus the workspace scene rules. A registered mock is an
// explicit statement that its host must be intercepted, so the capture plane
// admits those hosts even when captureHosts does not list them. Callers must
// hold capture.mu; endpoint device membership is owned by the capture plane
// lock, while ep.mu protects connections and flows.
func mockHostsForDevices(capture *capturePlane, workspace string, deviceIDs []string) []string {
	seen := map[string]bool{}
	hosts := []string{}
	collect := func(rules []Rule) {
		for _, rule := range rules {
			host := ruleHost(rule)
			if host == "" || seen[host] {
				continue
			}
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	for _, deviceID := range deviceIDs {
		collect(capture.deviceMocks[deviceID])
	}
	if state := capture.workspaces[workspace]; state != nil {
		collect(state.sceneRules)
	}
	return hosts
}

// ruleHost extracts the host a mock rule intercepts. An exact host wins;
// otherwise the host of an exact absolute URL is used. Rules that match only
// by path or method admit no additional host.
func ruleHost(rule Rule) string {
	if rule.Host != "" {
		return rule.Host
	}
	if rule.URL != "" {
		if parsed, err := url.Parse(rule.URL); err == nil {
			return parsed.Hostname()
		}
	}
	return ""
}

func captureHostMatches(host, port string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, allowed := range patterns {
		allowed = strings.ToLower(strings.TrimSuffix(allowed, "."))
		if allowedHost, allowedPort, err := net.SplitHostPort(allowed); err == nil {
			if port != allowedPort {
				continue
			}
			allowed = allowedHost
		}
		if allowed == host {
			return true
		}
		if strings.HasPrefix(allowed, "*.") && strings.HasSuffix(host, allowed[1:]) {
			return true
		}
	}
	return false
}

func (n *Netplane) captureEnvironment(workspace string) *networkEnvironment {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if state := n.capture.workspaces[workspace]; state != nil {
		return state.environment
	}
	return nil
}

func (n *Netplane) forwardCapture(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint) {
	if ep == nil {
		http.Error(w, "capture endpoint unavailable", http.StatusBadGateway)
		return
	}
	started := time.Now()
	flow := &Flow{
		FlowID:      store.ID("flow"),
		Method:      r.Method,
		URL:         absoluteURL(r, scheme),
		Protocol:    r.Proto,
		SourceLevel: "L3",
		At:          store.Now(),
	}
	if scheme == "http" {
		flow.SourceLevel = "L2"
	}
	flow.Grpc = grpcMediaType(r.Header.Get("Content-Type"))
	ep.mu.Lock()
	ep.seq++
	flow.Seq = ep.seq
	ep.mu.Unlock()
	n.capture.mu.Lock()
	if len(ep.devices) == 1 {
		for deviceID := range ep.devices {
			flow.DeviceID = deviceID
		}
	}
	n.capture.mu.Unlock()
	n.publishFlowEvent(ep, flow, "open")
	flow.RequestHeaders = headerMap(r.Header)
	requestBody, replay, truncated, err := captureRequestBody(r)
	if err != nil {
		http.Error(w, "request body unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "REQUEST_BODY_UNAVAILABLE")
		return
	}
	r.Body = replay
	flow.Truncated = truncated
	if !truncated {
		flow.RequestBodySHA256 = fmt.Sprintf("%x", sha256.Sum256(requestBody))
	}
	decodedRequest := decodeCapturedBody(requestBody, r.Header.Get("Content-Encoding"))
	flow.RequestBody, flow.RequestBodyBase64 = bodyText(decodedRequest)

	matchContext, cancelMatch := context.WithTimeout(r.Context(), 30*time.Second)
	rule, matchErr := n.matchCaptureRule(matchContext, ep.workspace, flow.DeviceID, r, requestBody, truncated, flow.RequestBodySHA256)
	cancelMatch()
	if matchErr != nil {
		flow.Error = "request_match_unavailable"
		http.Error(w, "request match unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	if rule != nil && rule.Action == "mock" && rule.State != nil {
		var exhausted string
		rule, exhausted = n.advanceMockSequence(flow.DeviceID, *rule)
		switch exhausted {
		case "passThrough":
			rule = nil
		case "failClosed":
			flow.RuleID = rule.ID
			flow.Mock = true
			flow.Error = "mock_sequence_exhausted"
			http.Error(w, "mock sequence exhausted", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}
	if rule != nil {
		flow.RuleID = rule.ID
		n.recordMockHit(ep.workspace, rule.ID)
		switch rule.Action {
		case "error":
			flow.Error = "injected_error"
			http.Error(w, "injected network error", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		case "disconnect":
			flow.Error = "injected_disconnect"
			flow.Incomplete = true
			n.finishFlow(ep, flow, started, "")
			panic(http.ErrAbortHandler)
		case "mock":
			flow.Mock = true
			flow.Status = rule.Status
			_, _ = io.Copy(io.Discard, r.Body)
			if rule.DelayMs > 0 {
				timer := time.NewTimer(time.Duration(rule.DelayMs) * time.Millisecond)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					flow.Error = "request_cancelled"
					n.finishFlow(ep, flow, started, "")
					return
				}
			}
			flow.ResponseHeaders = headerMap(rule.Headers)
			for name, values := range rule.Headers {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			body, err := n.mockRuleBody(r.Context(), *rule)
			if err != nil {
				flow.Error = "mock_body_unavailable"
				http.Error(w, "mock body unavailable", http.StatusBadGateway)
				n.finishFlow(ep, flow, started, "")
				return
			}
			w.Header().Del("Content-Length")
			if !rule.Grpc {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			}
			if rule.Grpc && rule.GrpcTrailersOnly != nil && !*rule.GrpcTrailersOnly {
				for name := range rule.Trailers {
					w.Header().Add("Trailer", name)
				}
			}
			if rule.Grpc && rule.GrpcTrailersOnly != nil && *rule.GrpcTrailersOnly {
				for name, values := range rule.Trailers {
					w.Header()[http.CanonicalHeaderKey(name)] = append([]string{}, values...)
				}
			}
			if rule.Status != 0 {
				w.WriteHeader(int(rule.Status))
			}
			_, _ = w.Write(body)
			if rule.Grpc {
				flow.ResponseTrailers = headerMap(rule.Trailers)
				if rule.GrpcTrailersOnly == nil || !*rule.GrpcTrailersOnly {
					for name, values := range rule.Trailers {
						w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
					}
				}
			}
			stored := body
			if len(stored) > captureBodyLimit {
				stored = stored[:captureBodyLimit]
				flow.Truncated = true
			}
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(stored)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}

	outgoing := r.Clone(r.Context())
	outgoing.Body = r.Body
	outgoing.RequestURI = ""
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = scheme
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Host = outgoing.URL.Host
	removeRequestHop(outgoing.Header, r.Header)
	environment := n.captureEnvironment(ep.workspace)
	if environment != nil {
		environment.applyHeaders(outgoing.Header)
	}
	if rule != nil && (rule.Action == "requestHeaders" || len(rule.RequestHeaderOverrides) != 0) {
		for name, values := range rule.RequestHeaderOverrides {
			outgoing.Header.Del(name)
			for _, value := range values {
				outgoing.Header.Add(name, value)
			}
		}
	}
	if rule != nil && rule.Direction == "request" {
		var patched []byte
		var patchErr error
		if rule.Action == "jsonPatch" && !jsonMediaType(r.Header.Get("Content-Type")) {
			patchErr = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			patched, patchErr = n.applyCapturePatch(ep.workspace, rule, decodedRequest, r.Header.Get("Grpc-Encoding"))
		}
		if patchErr == nil {
			outgoing.Body = io.NopCloser(bytes.NewReader(patched))
			outgoing.ContentLength = int64(len(patched))
			outgoing.Header.Del("Content-Encoding")
			outgoing.Header.Set("Content-Length", strconv.Itoa(len(patched)))
			flow.RequestBody, flow.RequestBodyBase64 = bodyText(patched)
			flow.Patched = true
		} else if rule.OnError != "passThrough" {
			flow.Incomplete = true
			flow.Error = "request_rewrite_not_applied"
			http.Error(w, "request rewrite failed", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}
	if webSocketUpgrade(r) {
		n.tunnelWebSocket(w, r, scheme, ep, flow, started, rule, environment)
		return
	}
	tlsConfig, err := upstreamTLSClientConfig(environment)
	if err != nil {
		flow.Error = "upstream_tls_config_error"
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	transport := upstreamTransport(tlsConfig)
	defer transport.CloseIdleConnections()
	if environment != nil {
		address, serverName, authority, overridden := overriddenUpstream(outgoing.URL, scheme, environment)
		if overridden {
			outgoing.URL.Host = address
			outgoing.Host = authority
			transport.TLSClientConfig.ServerName = serverName
		}
	}
	response, err := transport.RoundTrip(outgoing)
	if err != nil {
		flow.Error = "upstream_error"
		n.finishFlow(ep, flow, started, "")
		panic(http.ErrAbortHandler)
	}
	defer response.Body.Close()
	flow.Status = int64(response.StatusCode)
	flow.ResponseHeaders = headerMap(response.Header)
	flow.Grpc = flow.Grpc || grpcMediaType(response.Header.Get("Content-Type"))
	headers := response.Header.Clone()
	removeHop(headers)
	for name, values := range headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	for name := range response.Trailer {
		w.Header().Add("Trailer", name)
	}
	responsePatch := rule != nil && (len(rule.JsonPatches) > 0 || rule.Action == "patch") && rule.Direction != "request"
	if responsePatch {
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, captureBodyLimit+1))
		if readErr != nil {
			flow.Incomplete = true
			flow.Error = "response_incomplete"
		}
		if len(raw) > captureBodyLimit {
			flow.Truncated = true
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(raw)
			_, _ = io.Copy(w, response.Body)
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decodeCapturedBody(raw[:captureBodyLimit], response.Header.Get("Content-Encoding")))
			flow.ResponseTrailers = headerMap(response.Trailer)
			n.finishFlow(ep, flow, started, "")
			return
		}
		decoded := decodeCapturedBody(raw, response.Header.Get("Content-Encoding"))
		flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decoded)
		var patched []byte
		var patchErr error
		if rule.Action == "jsonPatch" && !jsonMediaType(response.Header.Get("Content-Type")) {
			patchErr = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			patched, patchErr = n.applyCapturePatch(ep.workspace, rule, decoded, response.Header.Get("Grpc-Encoding"))
		}
		if patchErr == nil {
			flow.OriginalResponseBody = flow.ResponseBody
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(patched)
			flow.Patched = true
			w.Header().Del("Content-Encoding")
			w.Header().Set("Content-Length", strconv.Itoa(len(patched)))
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(patched)
		} else {
			if rule.OnError != "passThrough" {
				flow.Incomplete = true
				flow.Error = "response_rewrite_not_applied"
				http.Error(w, "response rewrite failed", http.StatusBadGateway)
				n.finishFlow(ep, flow, started, "")
				return
			}
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(raw)
		}
		flow.ResponseTrailers = headerMap(response.Trailer)
		n.finishFlow(ep, flow, started, "")
		return
	}
	w.WriteHeader(response.StatusCode)
	writer := io.Writer(w)
	if flusher, ok := w.(http.Flusher); ok && (response.ContentLength < 0 || grpcMediaType(response.Header.Get("Content-Type")) || strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream")) {
		writer = flushWriter{writer: w, flusher: flusher}
	}
	raw, truncated, err := copyCaptureBody(writer, response.Body)
	if err != nil {
		flow.Incomplete = true
		flow.Error = "response_incomplete"
	}
	decoded := decodeCapturedBody(raw, response.Header.Get("Content-Encoding"))
	if truncated {
		flow.Truncated = true
	}
	flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decoded)
	for name, values := range response.Trailer {
		w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
	}
	flow.ResponseTrailers = headerMap(response.Trailer)
	n.finishFlow(ep, flow, started, "")
}

type flushWriter struct {
	writer  io.Writer
	flusher http.Flusher
}

func (w flushWriter) Write(body []byte) (int, error) {
	n, err := w.writer.Write(body)
	w.flusher.Flush()
	return n, err
}

func absoluteURL(r *http.Request, scheme string) string {
	if r.URL.IsAbs() {
		return r.URL.String()
	}
	host := r.Host
	return scheme + "://" + host + r.URL.RequestURI()
}

func captureRequestBody(r *http.Request) ([]byte, io.ReadCloser, bool, error) {
	if r.Body == nil {
		return nil, http.NoBody, false, nil
	}
	limited := io.LimitReader(r.Body, captureBodyLimit+1)
	prefix, err := io.ReadAll(limited)
	if err != nil {
		return nil, nil, false, err
	}
	truncated := len(prefix) > captureBodyLimit
	raw := prefix
	if truncated {
		raw = raw[:captureBodyLimit]
	}
	replay := io.MultiReader(bytes.NewReader(prefix), r.Body)
	return raw, io.NopCloser(replay), truncated, nil
}

func copyCaptureBody(w io.Writer, body io.Reader) ([]byte, bool, error) {
	var captured bytes.Buffer
	buffer := &limitedBuffer{buffer: &captured, limit: captureBodyLimit}
	_, err := io.Copy(io.MultiWriter(w, buffer), body)
	return captured.Bytes(), buffer.truncated, err
}

type limitedBuffer struct {
	buffer    *bytes.Buffer
	limit     int
	truncated bool
}

func (w *limitedBuffer) Write(body []byte) (int, error) {
	remaining := w.limit - w.buffer.Len()
	if remaining > 0 {
		if len(body) < remaining {
			remaining = len(body)
		}
		_, _ = w.buffer.Write(body[:remaining])
		if remaining < len(body) {
			w.truncated = true
		}
	} else if len(body) != 0 {
		w.truncated = true
	}
	return len(body), nil
}

func decodeCapturedBody(raw []byte, encoding string) []byte {
	decoded, err := DecodeHTTPContent(raw, encoding)
	if err != nil {
		return raw
	}
	if len(decoded) > captureBodyLimit {
		return decoded[:captureBodyLimit]
	}
	return decoded
}

func bodyText(body []byte) (string, bool) {
	if utf8.Valid(body) {
		return string(body), false
	}
	return base64.StdEncoding.EncodeToString(body), true
}
