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
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/internal/store"
	"golang.org/x/net/http2"
)

const captureBodyLimit = 1 << 20

func (n *Netplane) serveCapture(ep *captureEndpoint, accepted *captureConn, w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
		port = ""
	}
	if isCAMagicHost(host) {
		n.capture.mu.Lock()
		active := len(ep.devices) != 0
		n.capture.mu.Unlock()
		if active {
			serveCaptureCA(ep, w, r)
			return
		}
	}
	if port == "" {
		port = "80"
		if r.Method == http.MethodConnect {
			port = "443"
		}
	}
	if captureTargetIsSelf(ep, host, port) {
		// A client that points the proxy at its own listener — observed on a
		// Harmony diagnostics browser opening the capture address as an HTTP
		// origin — would otherwise be relayed back into this endpoint, which
		// accepts the connection as a new proxy request and recurses without
		// bound. Refuse before any forwarding, flow or retry can start.
		http.Error(w, "CAPTURE_PROXY_LOOP: request target is this capture listener", http.StatusBadGateway)
		return
	}
	if r.Method != http.MethodConnect {
		if r.URL.Scheme == "" {
			r.URL.Scheme = "http"
		}
		if r.URL.Host == "" {
			r.URL.Host = r.Host
		}
		var upstream captureUpstream
		defer upstream.close()
		if !n.captureHost(ep, accepted, host, port) {
			// A plain-HTTP request for a host outside the capture boundary is
			// foreign traffic the device only happened to send through this
			// proxy: it keeps the plain system-proxy route and never sees the
			// workspace environment.
			n.forwardUncaptured(w, r, "http", ep, nil, &upstream)
			return
		}
		defer func() {
			ep.mu.Lock()
			accepted.intercepted = false
			ep.mu.Unlock()
		}()
		n.forwardCapture(w, r, "http", ep, &upstream)
		return
	}
	n.connectCapture(ep, accepted, w, r, host, port)
}

// captureTargetIsSelf reports whether host:port is the very listener this
// endpoint accepts on: the advertised proxy address, or the exact loopback
// address the listener is bound to. Other hosts and ports never match.
func captureTargetIsSelf(ep *captureEndpoint, host, port string) bool {
	if ep == nil {
		return false
	}
	if port != strconv.Itoa(ep.port) {
		return false
	}
	trimmed := strings.TrimSuffix(host, ".")
	if proxyHost, _, err := net.SplitHostPort(ep.proxy); err == nil && strings.EqualFold(trimmed, strings.TrimSuffix(proxyHost, ".")) {
		return true
	}
	// The listener binds 127.0.0.1 for simulators or 0.0.0.0 for physical
	// devices. Both accept loopback, but only the exact bound address is
	// certainly this endpoint: 127.0.0.2 on a 127.0.0.1-bound port belongs
	// to a different service and must never be blocked. Wildcard covers
	// every loopback spelling. No DNS lookup happens here; localhost and
	// literal addresses are the only spellings compared.
	listenHost, _, err := net.SplitHostPort(ep.listener.Addr().String())
	if err != nil {
		return false
	}
	listenIP := net.ParseIP(listenHost)
	if listenIP == nil || !listenIP.IsLoopback() && !listenIP.IsUnspecified() {
		return false
	}
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	target := net.ParseIP(trimmed)
	if target == nil || !target.IsLoopback() {
		return false
	}
	if listenIP.IsUnspecified() {
		return true
	}
	return target.Equal(listenIP)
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

func (n *Netplane) connectCapture(ep *captureEndpoint, accepted *captureConn, w http.ResponseWriter, r *http.Request, host, port string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	confirm := func() error {
		if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return err
		}
		return rw.Flush()
	}
	refuse := func() error {
		_, writeErr := rw.WriteString("HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		if writeErr != nil {
			return writeErr
		}
		return rw.Flush()
	}
	// Hijacking ends the CONNECT request while the tunnel remains owned by this
	// connection. net/http cancels the request context when the handler returns,
	// so carrying that context into the tunnel aborts the TLS handshake and then
	// resets clients before capture even starts.
	n.tunnelCapture(ep, accepted, &bufferedConn{Conn: raw, reader: rw.Reader}, r.Host, host, port, confirm, refuse)
}

// tunnelCapture carries one negotiated CONNECT tunnel through capture or
// passthrough. It is the single implementation behind both entry points: an
// HTTP CONNECT request and a SOCKS5 CONNECT handshake. Uncaptured hosts relay
// raw; captured hosts serve plain HTTP when the client does not open TLS, and
// are MITM'd when the first byte is a TLS handshake.
//
// Captured targets confirm before reading tunneled bytes, since TLS terminates
// here. Passthrough targets confirm once the upstream connection is open.
func (n *Netplane) tunnelCapture(ep *captureEndpoint, accepted *captureConn, conn *bufferedConn, target, host, port string, confirm, refuse func() error) {
	if captureTargetIsSelf(ep, host, port) {
		// SOCKS CONNECT reaches this path without serveCapture's self guard.
		// Reject the recursive target before dialing it.
		_ = refuse()
		return
	}
	ctx := context.Background()
	if !n.captureHost(ep, accepted, host, port) {
		upstream, err := dialTunnel(ctx, target)
		if err != nil {
			_ = refuse()
			return
		}
		defer upstream.Close()
		if err := confirm(); err != nil {
			return
		}
		// The shared Mac proxy can carry host applications' long-lived
		// connections. After the system proxy is restored, an established
		// tunnel outside capture still belongs to its peers and the Engine.
		if ep.port == MacProxyPort && ep.releaseConn(accepted) {
			ctx = n.capture.macTunnelContext
		}
		relayTunnel(ctx, conn, upstream)
		return
	}
	if err := confirm(); err != nil {
		return
	}
	first, err := conn.reader.Peek(1)
	if err != nil {
		slog.Warn("Capture TLS peek failed", "proxyPort", ep.port, "host", host, "stage", "peek", "error", err)
		return
	}
	var upstream captureUpstream
	defer upstream.close()
	if first[0] != 0x16 {
		handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			in.URL.Scheme = "http"
			in.URL.Host = target
			n.forwardCapture(out, in, "http", ep, &upstream)
		})
		serveOneConn(conn, handler)
		return
	}
	leaf, err := ep.ca.Leaf(host)
	if err != nil {
		slog.Warn("Capture TLS leaf failed", "proxyPort", ep.port, "host", host, "stage", "leaf", "error", err)
		return
	}
	tunnel := tls.Server(conn, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{*leaf},
		NextProtos:   []string{"h2", "http/1.1"},
	})
	if err := tunnel.HandshakeContext(ctx); err != nil {
		slog.Warn("Capture TLS handshake failed", "proxyPort", ep.port, "host", host, "stage", "handshake", "error", err)
		return
	}
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		in.URL.Scheme = "https"
		in.URL.Host = target
		n.forwardCapture(out, in, "https", ep, &upstream)
	})
	if tunnel.ConnectionState().NegotiatedProtocol == "h2" {
		var server http2.Server
		server.ServeConn(tunnel, &http2.ServeConnOpts{Handler: handler})
		return
	}
	serveOneConn(tunnel, handler)
}

// forwardUncaptured relays a request that interception never claims. The
// caller decides which environment applies: same-host traffic outside the
// URL boundary passes the workspace environment so the route override still
// reaches the pinned target, while foreign hosts pass nil and keep the plain
// system-proxy route. Either way no flow is written and no mock or workspace
// header mutation applies.
func (n *Netplane) forwardUncaptured(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint, environment *networkEnvironment, upstream *captureUpstream) {
	if webSocketUpgrade(r) {
		n.tunnelWebSocket(w, r, scheme, ep, nil, time.Now(), nil, environment)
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
	transport, err := upstream.forRequest(outgoing, environment)
	if err != nil {
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.release(transport)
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
	announceTrailers(w, response.Trailer)
	w.WriteHeader(response.StatusCode)
	writer := io.Writer(w)
	if flusher, ok := w.(http.Flusher); ok && (response.ContentLength < 0 || grpcMediaType(response.Header.Get("Content-Type")) || strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream")) {
		writer = flushWriter{writer: w, flusher: flusher}
	}
	_, _ = io.Copy(writer, response.Body)
	forwardTrailers(w, response.Trailer)
}

func announceTrailers(w http.ResponseWriter, trailers http.Header) {
	if len(trailers) == 0 {
		return
	}
	// An HTTP/1.1 client needs chunked framing to receive trailing fields.
	w.Header().Del("Content-Length")
	for name := range trailers {
		w.Header().Add("Trailer", name)
	}
}

// HTTP/2 can supply previously undeclared trailers only after body EOF.
func forwardTrailers(w http.ResponseWriter, trailers http.Header) {
	for name, values := range trailers {
		w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
	}
}

// A CONNECT tunnel pins one destination. Requests share its upstream
// connections, but URL matching, mocks and header changes remain per request.
// Plain HTTP requests outside a tunnel have their own short-lived owner.
type captureUpstream struct {
	mu          sync.Mutex
	environment *networkEnvironment
	transport   *http.Transport
	closed      bool
}

func (u *captureUpstream) forRequest(req *http.Request, env *networkEnvironment) (*http.Transport, error) {
	serverName := ""
	if env != nil {
		if address, host, authority, ok := overriddenUpstream(req.URL, req.URL.Scheme, env); ok {
			req.URL.Host, req.Host, serverName = address, authority, host
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil, net.ErrClosed
	}
	if u.transport != nil && u.environment == env {
		return u.transport, nil
	}
	config, err := upstreamTLSClientConfig(env)
	if err != nil {
		return nil, err
	}
	config.ServerName = serverName
	if u.transport != nil {
		u.transport.CloseIdleConnections()
	}
	u.environment = env
	u.transport = upstreamTransport(config)
	return u.transport, nil
}

func (u *captureUpstream) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed = true
	if u.transport != nil {
		u.transport.CloseIdleConnections()
	}
}

// Closing idle connections leaves active HTTP/2 streams alone. When a stream
// outlives the tunnel or its environment, retire the connection at body close.
func (u *captureUpstream) release(transport *http.Transport) {
	u.mu.Lock()
	retired := u.closed || u.transport != transport
	u.mu.Unlock()
	if retired {
		transport.CloseIdleConnections()
	}
}

func serveOneConn(conn net.Conn, handler http.Handler) {
	listener := &oneListener{conn: &notifyConn{Conn: conn, done: make(chan struct{})}}
	server := &http.Server{Handler: handler}
	_ = server.Serve(listener)
}

func (n *Netplane) captureHost(ep *captureEndpoint, accepted *captureConn, host, port string) bool {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if len(ep.devices) == 0 {
		return false
	}
	deviceIDs := make([]string, 0, len(ep.devices))
	for deviceID := range ep.devices {
		deviceIDs = append(deviceIDs, deviceID)
	}
	var hosts []string
	if state := n.capture.workspaces[ep.workspace]; state != nil {
		hosts = append([]string(nil), state.hosts...)
	}
	mockHosts := mockHostsForDevices(n.capture, ep.workspace, deviceIDs)
	hosts = append(hosts, mockHosts...)
	if !captureHostMatches(host, port, hosts) {
		return false
	}
	ep.mu.Lock()
	accepted.intercepted = true
	ep.mu.Unlock()
	return true
}

// mockHostsForDevices collects the hosts declared by the mock rules active on
// the given devices, plus the workspace scene rules. A registered mock is an
// explicit statement that its host must be intercepted, so the capture plane
// admits those hosts even when captureHosts does not list them. Callers must
// hold capture.mu.
func mockHostsForDevices(capture *capturePlane, workspace string, deviceIDs []string) []string {
	seen := map[string]bool{}
	hosts := []string{}
	collect := func(rules []Rule) {
		for _, rule := range rules {
			_, port, pattern := ruleHost(rule)
			if pattern == "" || seen[pattern] {
				continue
			}
			seen[pattern] = true
			if port != "" {
				hosts = append(hosts, net.JoinHostPort(pattern, port))
				continue
			}
			hosts = append(hosts, pattern)
		}
	}
	for _, deviceID := range deviceIDs {
		if attempt := capture.deviceAttempts[deviceID]; attempt != nil {
			collect(attempt.rules.items)
			collect(attempt.sceneRules.items)
		}
	}
	if state := capture.workspaces[workspace]; state != nil {
		collect(state.sceneRules.items)
	}
	return hosts
}

// ruleHost derives the interception boundary one mock rule declares. URL rules
// take the URL's hostname; bare rule hosts are host-only because mock matching
// (ruleMatch) compares hostnames without ports, so ports are never derived and
// the rule matches the host on every port. Rules matching only by path or
// method declare no host.
func ruleHost(rule Rule) (scheme, port, host string) {
	if rule.URL != "" {
		if parsed, err := url.Parse(rule.URL); err == nil {
			return parsed.Scheme, parsed.Port(), parsed.Hostname()
		}
	}
	return "", "", rule.Host
}

// captureHostMatches reports whether host:port is inside the interception
// boundary the patterns declare. Patterns are bare hosts (any port),
// host:port, wildcard hosts, or URLs; CONNECT-time callers pass no scheme, so
// URL entries match by their host:port alone. captureRequestMatches is the
// request-time form and additionally compares each URL entry's scheme.
func captureHostMatches(host, port string, patterns []string) bool {
	return captureRequestMatches(host, port, "", patterns)
}

func captureRequestMatches(host, port, scheme string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, allowed := range patterns {
		if strings.Contains(allowed, "://") {
			target, err := url.Parse(allowed)
			if err != nil {
				continue
			}
			if scheme != "" && !strings.EqualFold(target.Scheme, scheme) {
				continue
			}
			targetPort := target.Port()
			if targetPort == "" {
				targetPort = "80"
				if target.Scheme == "https" {
					targetPort = "443"
				}
			}
			if port != targetPort {
				continue
			}
			allowed = target.Hostname()
		}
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

func (n *Netplane) captureRequest(ep *captureEndpoint, request *http.Request) bool {
	n.capture.mu.Lock()
	if len(ep.devices) == 0 {
		n.capture.mu.Unlock()
		return false
	}
	var targets []string
	var sets []captureRules
	if state := n.capture.workspaces[ep.workspace]; state != nil {
		targets = append(targets, state.hosts...)
		sets = append(sets, state.sceneRules)
	}
	for deviceID := range ep.devices {
		if attempt := n.capture.deviceAttempts[deviceID]; attempt != nil {
			sets = append(sets, attempt.rules)
			sets = append(sets, attempt.sceneRules)
		}
	}
	n.capture.mu.Unlock()

	host := request.URL.Hostname()
	port := request.URL.Port()
	if port == "" {
		port = "80"
		if request.URL.Scheme == "https" {
			port = "443"
		}
	}
	for _, target := range targets {
		if !strings.Contains(target, "://") {
			if captureHostMatches(host, port, []string{target}) {
				return true
			}
			continue
		}
		pattern, err := url.Parse(target)
		if err != nil || !captureRequestMatches(host, port, request.URL.Scheme, []string{target}) {
			continue
		}
		path := pattern.Path
		if path == "" {
			path = "/"
		}
		if strings.HasSuffix(path, "*") {
			if !strings.HasPrefix(request.URL.Path, strings.TrimSuffix(path, "*")) {
				continue
			}
		} else if request.URL.Path != path {
			continue
		}
		query, err := url.ParseQuery(pattern.RawQuery)
		if err != nil {
			continue
		}
		actual := request.URL.Query()
		matched := true
		for key, values := range query {
			if len(actual[key]) != len(values) {
				matched = false
				break
			}
			for index, value := range values {
				if actual[key][index] != value {
					matched = false
					break
				}
			}
		}
		if matched {
			return true
		}
	}
	for _, set := range sets {
		if set.err != nil {
			continue
		}
		match := &requestMatch{request: request, patterns: set.patterns}
		for _, rule := range set.items {
			if matched, _ := ruleMatch(rule, match); matched {
				return true
			}
		}
	}
	return false
}

func (n *Netplane) captureEnvironment(ep *captureEndpoint) *networkEnvironment {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if state := n.capture.workspaces[ep.workspace]; len(ep.devices) != 0 && state != nil {
		return state.environment
	}
	return nil
}

func (n *Netplane) forwardCapture(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint, upstream *captureUpstream) {
	if ep == nil {
		http.Error(w, "capture endpoint unavailable", http.StatusBadGateway)
		return
	}
	if !n.captureRequest(ep, r) {
		// The host was admitted into the decryption tunnel, so this request
		// is same-host traffic outside the URL boundary: it borrows the
		// workspace environment's route override exactly like a captured
		// request would, without flows, mocks or header mutations.
		n.forwardUncaptured(w, r, scheme, ep, n.captureEnvironment(ep), upstream)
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
	n.openFlow(ep, flow)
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
	rule, matchErr := n.matchCaptureRule(matchContext, ep.workspace, flow, r, requestBody, truncated, flow.RequestBodySHA256)
	cancelMatch()
	if matchErr != nil {
		flow.Error = "request_match_unavailable"
		http.Error(w, "request match unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	if rule != nil && rule.Action == "mock" && rule.State != nil {
		var exhausted string
		rule, exhausted = n.advanceMockSequence(flow, *rule)
		switch exhausted {
		case "passThrough":
			rule = nil
		case "failClosed", "attemptEnded":
			flow.RuleID = rule.ID
			flow.Mock = true
			flow.Error = "mock_sequence_exhausted"
			if exhausted == "attemptEnded" {
				flow.Error = "mock_attempt_ended"
			}
			http.Error(w, strings.ReplaceAll(flow.Error, "_", " "), http.StatusBadGateway)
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
			body, err := n.mockRuleBody(r.Context(), ep.workspace, *rule)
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
	environment := n.captureEnvironment(ep)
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
	transport, err := upstream.forRequest(outgoing, environment)
	if err != nil {
		flow.Error = "upstream_tls_config_error"
		if errors.Is(err, net.ErrClosed) {
			flow.Error = "request_cancelled"
		}
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	defer upstream.release(transport)
	var handshakeFailed atomic.Bool
	trace := &httptrace.ClientTrace{TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
		handshakeFailed.Store(err != nil)
	}}
	outgoing = outgoing.WithContext(httptrace.WithClientTrace(outgoing.Context(), trace))
	response, err := transport.RoundTrip(outgoing)
	if err != nil {
		flow.Error = "upstream_error"
		if handshakeFailed.Load() {
			flow.Error = "upstream_tls_handshake_failed"
		}
		slog.Warn("Capture upstream round trip failed", "flowId", flow.FlowID, "host", r.URL.Hostname(), "code", flow.Error, "error", err)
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
	responsePatch := rule != nil && (len(rule.JsonPatches) > 0 || rule.Action == "patch") && rule.Direction != "request"
	if responsePatch {
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, captureBodyLimit+1))
		announceTrailers(w, response.Trailer)
		if readErr != nil {
			flow.Incomplete = true
			flow.Error = "response_incomplete"
		}
		if len(raw) > captureBodyLimit {
			flow.Truncated = true
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(raw)
			_, _ = io.Copy(w, response.Body)
			forwardTrailers(w, response.Trailer)
			captureResponseBody(flow, raw[:captureBodyLimit], response.Header.Get("Content-Encoding"))
			flow.ResponseTrailers = headerMap(response.Trailer)
			n.finishFlow(ep, flow, started, "")
			return
		}
		decoded := captureResponseBody(flow, raw, response.Header.Get("Content-Encoding"))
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
			if len(response.Trailer) == 0 {
				w.Header().Set("Content-Length", strconv.Itoa(len(patched)))
			}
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
		forwardTrailers(w, response.Trailer)
		flow.ResponseTrailers = headerMap(response.Trailer)
		n.finishFlow(ep, flow, started, "")
		return
	}
	announceTrailers(w, response.Trailer)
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
	if truncated {
		flow.Truncated = true
	}
	captureResponseBody(flow, raw, response.Header.Get("Content-Encoding"))
	forwardTrailers(w, response.Trailer)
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

func captureResponseBody(flow *Flow, raw []byte, encoding string) []byte {
	if len(raw) != 0 {
		decoded, err := DecodeHTTPContent(raw, encoding)
		if err != nil {
			flow.Incomplete = true
			flow.DecodeError = err.Error()
		} else {
			raw = decoded
		}
	}
	if len(raw) > captureBodyLimit {
		flow.Truncated = true
		raw = raw[:captureBodyLimit]
	}
	flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(raw)
	return raw
}

func bodyText(body []byte) (string, bool) {
	if utf8.Valid(body) {
		return string(body), false
	}
	return base64.StdEncoding.EncodeToString(body), true
}
