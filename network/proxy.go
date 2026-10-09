package network

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/elazarl/goproxy"
)

type Rule struct {
	SchemaHash    string                     `json:"schemaHash,omitempty"`
	Patches       []PBPatch                  `json:"patches,omitempty"`
	Mode          string                     `json:"mode,omitempty"`
	ID            string                     `json:"id"`
	Host          string                     `json:"host"`
	Path          string                     `json:"path"`
	Method        string                     `json:"method"`
	Protocol      string                     `json:"protocol"`
	Body          json.RawMessage            `json:"body"`
	RequestFields map[string]json.RawMessage `json:"requestFields"`
	QueryFields   map[string]string          `json:"queryFields,omitempty"`
	Marker        string                     `json:"marker,omitempty"`
	Status        int                        `json:"status"`
	GRPCStatus    int                        `json:"grpcStatus"`
	Headers       map[string]string          `json:"headers"`
	Trailers      map[string]string          `json:"trailers"`
	DelayMS       int                        `json:"delayMs"`
	Required      bool                       `json:"required"`
	encoded       []byte
}

func disjointQueryFields(a, b map[string]string) bool {
	for key, value := range a {
		if other, ok := b[key]; ok && other != value {
			return true
		}
	}
	return false
}

func standardMode(mode string) bool {
	return mode == "" || mode == "replace" || mode == "overlay" || mode == "pb_patch" || mode == "json_patch"
}

type Scene struct {
	ID          string   `json:"id"`
	ProfileID   string   `json:"profileId"`
	Rules       []Rule   `json:"rules"`
	StrictHosts []string `json:"strictHosts"`
}
type Flow struct {
	WebSocketFrames  []WebSocketFrame `json:"webSocketFrames,omitempty"`
	StreamState      string           `json:"streamState,omitempty"`
	DroppedFrames    int              `json:"droppedFrames,omitempty"`
	RequestMetadata  map[string]any   `json:"requestMetadata,omitempty"`
	ResponseMetadata map[string]any   `json:"responseMetadata,omitempty"`
	RequestHeaders   http.Header      `json:"requestHeaders,omitempty"`
	ResponseHeaders  http.Header      `json:"responseHeaders,omitempty"`
	ContentType      string           `json:"contentType,omitempty"`
	Protocol         string           `json:"protocol,omitempty"`
	DecodeError      string           `json:"decodeError,omitempty"`
	ClientAddress    string           `json:"clientAddress,omitempty"`
	ID               string           `json:"id"`
	ScenarioID       string           `json:"scenarioId"`
	SchemaHash       string           `json:"schemaHash,omitempty"`
	RuleID           string           `json:"ruleId,omitempty"`
	Method           string           `json:"method"`
	URL              string           `json:"url"`
	StartedAt        string           `json:"startedAt"`
	EndedAt          string           `json:"endedAt,omitempty"`
	Status           int              `json:"status"`
	GRPCStatus       string           `json:"grpcStatus,omitempty"`
	Trailers         http.Header      `json:"trailers,omitempty"`
	UpstreamBytes    []byte           `json:"upstreamBytes,omitempty"`
	AppliedPatches   []PBPatch        `json:"appliedPatches,omitempty"`
	PatchSkipped     string           `json:"patchSkipped,omitempty"`
	UpstreamJSON     json.RawMessage  `json:"upstreamJson,omitempty"`
	UpstreamSHA256   string           `json:"upstreamSha256,omitempty"`
	RequestJSON      json.RawMessage  `json:"requestJson,omitempty"`
	RequestComplete  bool             `json:"requestComplete"`
	RequestError     string           `json:"requestError,omitempty"`
	ResponseJSON     json.RawMessage  `json:"responseJson,omitempty"`
	RequestBytes     []byte           `json:"requestBytes,omitempty"`
	ResponseBytes    []byte           `json:"responseBytes,omitempty"`
	Error            string           `json:"error,omitempty"`
	Truncated        bool             `json:"truncated"`
	Complete         bool             `json:"complete"`
}
type Service struct {
	archiveDir                  string
	archiveError                string
	archiveErrorsByClient       map[string]string
	mu                          sync.Mutex
	Registry                    *Registry
	scene                       Scene
	flows                       []*Flow
	flowIDs                     []string
	inflight                    int
	inflightByClient            map[string]int
	dropped                     int
	droppedByClient             map[string]int
	unassignedDropped           int
	flowClients                 map[string]string
	captureLimit                int
	Proxy                       *goproxy.ProxyHttpServer
	interceptionFailures        []InterceptionFailure
	interceptionOverflows       map[string]*InterceptionFailure
	droppedInterceptionFailures int
	profiles                    map[string]ProtocolProfile
	profile                     ProtocolProfile
	connectClients              map[uint16]connectClient
	clientScenarios             map[string]string
	knownClients                map[string]bool
}
type transaction struct {
	overlay         *Rule
	flow            *Flow
	registry        *Registry
	request         *captureReader
	grpc            bool
	method          string
	requestEncoding string
	profile         ProtocolProfile
	clientAddress   string
	released        bool
}

type connectClient struct {
	address string
	at      time.Time
}

// releaseInflight decrements the in-flight counter exactly once per transaction,
// no matter which termination path fires. The counter has a single increment (in
// request) but several possible endings — a captured response body reaching EOF,
// a nil response, a WebSocket upgrade, or an upstream RoundTrip failure that
// bypasses OnResponse entirely — and the Activate/LoadSchema guard breaks if a
// slot is released twice (negative counter admits a change mid-request) or never
// (positive counter wedges the workspace). Callers must hold s.mu.
func (s *Service) releaseInflight(tx *transaction) {
	if tx.released {
		return
	}
	tx.released = true
	s.inflight--
	if tx.clientAddress != "" {
		s.inflightByClient[tx.clientAddress]--
		if s.inflightByClient[tx.clientAddress] <= 0 {
			delete(s.inflightByClient, tx.clientAddress)
		}
	}
}

type captureReader struct {
	source    io.ReadCloser
	buf       bytes.Buffer
	limit     int
	truncated bool
	once      sync.Once
	onEnd     func([]byte, bool, error)
}

func (r *captureReader) Read(p []byte) (int, error) {
	n, e := r.source.Read(p)
	if n > 0 {
		keep := n
		if keep > r.limit-r.buf.Len() {
			keep = r.limit - r.buf.Len()
			r.truncated = true
		}
		if keep > 0 {
			r.buf.Write(p[:keep])
		}
	}
	if e != nil {
		r.finish(e)
	}
	return n, e
}
func (r *captureReader) finish(e error) {
	r.once.Do(func() {
		if r.onEnd != nil {
			r.onEnd(append([]byte(nil), r.buf.Bytes()...), r.truncated, e)
		}
	})
}
func (r *captureReader) Close() error {
	e := r.source.Close()
	r.finish(fmt.Errorf("body closed before observed EOF"))
	return e
}
func NewService(ca tls.Certificate, profiles ...ProtocolProfile) *Service {
	core := CoreProtocolProfile{}
	s := &Service{captureLimit: 1 << 20, profiles: map[string]ProtocolProfile{core.ID(): core}, profile: core, inflightByClient: map[string]int{}, droppedByClient: map[string]int{}, flowClients: map[string]string{}, connectClients: map[uint16]connectClient{}, clientScenarios: map[string]string{}, knownClients: map[string]bool{}, archiveErrorsByClient: map[string]string{}, interceptionOverflows: map[string]*InterceptionFailure{}}
	for _, profile := range profiles {
		if profile != nil {
			s.profiles[profile.ID()] = profile
		}
	}
	p := goproxy.NewProxyHttpServer()
	p.Logger = interceptionLogger{service: s, delegate: p.Logger}
	p.AllowHTTP2 = true
	p.Tr = &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: 1 * time.Second, MaxIdleConnsPerHost: 32, MaxConnsPerHost: 128}
	p.OnRequest().HandleConnect(goproxy.FuncHttpsHandler(func(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
		s.rememberConnectClient(ctx.Session, ctx.Req.RemoteAddr)
		return &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: goproxy.TLSConfigFromCA(&ca)}, host
	}))
	p.OnRequest().DoFunc(s.request)
	p.OnResponse().DoFunc(s.response)
	s.Proxy = p
	return s
}
func (s *Service) LoadSchema(file string) error {
	registry, err := LoadSchema(file)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Registry != nil && registry.Hash == s.Registry.Hash {
		return nil // No registry mutation: requests may keep using the same snapshot.
	}
	if s.inflight > 0 {
		return fmt.Errorf("active requests prevent schema changes")
	}
	if s.Registry != nil && registry.Hash != s.Registry.Hash {
		for _, rule := range s.scene.Rules {
			if rule.Protocol == "grpc" {
				return fmt.Errorf("deactivate gRPC rules before changing their schema")
			}
		}
	}
	s.Registry = registry
	return nil
}
func (s *Service) SchemaHash() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Registry == nil {
		return ""
	}
	return s.Registry.Hash
}
func (s *Service) Activate(scene Scene) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight > 0 {
		return fmt.Errorf("%d requests still active", s.inflight)
	}
	profile, ok := s.profiles[scene.ProfileID]
	if !ok || scene.ProfileID == "" {
		return fmt.Errorf("unknown or missing protocol profile %q", scene.ProfileID)
	}
	// Validate a private copy; failed activation must not mutate the active scene.
	scene.Rules = append([]Rule(nil), scene.Rules...)
	seen := map[string]bool{}
	for i := range scene.Rules {
		r := &scene.Rules[i]
		r.Patches = append([]PBPatch(nil), r.Patches...)
		if r.ID == "" || seen[r.ID] {
			return fmt.Errorf("missing or duplicate rule id")
		}
		seen[r.ID] = true
		if len(r.Body) > 0 {
			body, err := exactJSONBytes(r.Body)
			if err != nil {
				return fmt.Errorf("%s body: %w", r.ID, err)
			}
			r.Body = body
		}
		for j := range r.Patches {
			if len(r.Patches[j].Value) == 0 {
				continue
			}
			value, err := exactJSONBytes(r.Patches[j].Value)
			if err != nil {
				return fmt.Errorf("%s patch: %w", r.ID, err)
			}
			r.Patches[j].Value = value
		}
		profileMode, err := profile.ValidateRule(*r, s.Registry)
		if err != nil {
			return fmt.Errorf("%s profile rule: %w", r.ID, err)
		}
		if !standardMode(r.Mode) && !profileMode {
			return fmt.Errorf("unsupported mock mode")
		}
		if !profileMode && r.Marker != "" {
			return fmt.Errorf("test marker is only valid for event acknowledgement")
		}
		if r.Mode == "overlay" && (r.Protocol != "json" || len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200)) {
			return fmt.Errorf("overlay supports JSON body only, preserving upstream response properties")
		}
		if r.Mode == "pb_patch" {
			if r.Protocol != "grpc" || len(r.RequestFields) == 0 || r.SchemaHash == "" || s.Registry == nil || r.SchemaHash != s.Registry.Hash {
				return fmt.Errorf("PB patch requires matching schema and unary request identity")
			}
			if len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200) {
				return fmt.Errorf("PB patch preserves upstream response properties")
			}
			if err := validatePatches(r.Patches, profile); err != nil {
				return err
			}
		} else if r.Mode == "json_patch" {
			if r.Protocol != "json" || len(r.RequestFields) > 0 || r.SchemaHash != "" || len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200) {
				return fmt.Errorf("JSON patch requires JSON and preserves upstream response properties")
			}
			if err := validatePatches(r.Patches, profile); err != nil {
				return err
			}
		} else if len(r.Patches) > 0 || r.Marker != "" {
			if !profileMode {
				return fmt.Errorf("PB patch metadata requires pb_patch mode")
			}
		}
		if r.SchemaHash != "" && (r.Protocol != "grpc" || s.Registry == nil || r.SchemaHash != s.Registry.Hash) {
			return fmt.Errorf("rule schema hash does not match the active protobuf descriptor")
		}
		if r.Host == "" || !strings.HasPrefix(r.Path, "/") || r.Method == "" {
			return fmt.Errorf("rule requires exact host, path and method")
		}
		for key, value := range r.QueryFields {
			if key == "" || len(key) > 128 || len(value) > 512 || strings.ContainsAny(key+value, "\r\n") {
				return fmt.Errorf("invalid query-field matcher")
			}
		}
		if r.Status == 0 {
			r.Status = 200
		}
		if r.Status < 100 || r.Status > 599 || r.DelayMS < 0 || r.DelayMS > 120000 || r.GRPCStatus < 0 || r.GRPCStatus > 16 {
			return fmt.Errorf("invalid response parameters")
		}
		if r.Protocol == "grpc" {
			if s.Registry == nil {
				return fmt.Errorf("gRPC rule needs schema")
			}
			streaming, err := s.Registry.Streaming(r.Path)
			if err != nil {
				return err
			}
			if streaming {
				return fmt.Errorf("streaming RPC mocks require an explicit message sequence; single-response mock refused")
			}
			var b []byte
			var e error
			if r.Mode != "pb_patch" {
				b, e = s.Registry.Encode(r.Path, r.Body, false)
			}
			if e != nil {
				return fmt.Errorf("%s: %w", r.ID, e)
			}
			r.encoded = b
		} else if r.Protocol == "json" {
			if !json.Valid(r.Body) {
				return fmt.Errorf("invalid JSON rule")
			}
			r.encoded = append([]byte(nil), r.Body...)
		} else {
			return fmt.Errorf("unsupported protocol")
		}
		if len(r.RequestFields) > 0 {
			if r.Protocol != "grpc" {
				return fmt.Errorf("request-field matching currently requires unary gRPC")
			}
			if err := validateRequestFields(r.RequestFields); err != nil {
				return err
			}
			if err := s.Registry.validateRequestPaths(r.Path, r.RequestFields); err != nil {
				return err
			}
		}
		for j := 0; j < i; j++ {
			prev := scene.Rules[j]
			if prev.Host == r.Host && prev.Path == r.Path && prev.Method == r.Method && !disjointRequestFields(prev.RequestFields, r.RequestFields) && !disjointQueryFields(prev.QueryFields, r.QueryFields) {
				return fmt.Errorf("ambiguous matching rules: %s, %s", prev.ID, r.ID)
			}
		}
	}
	s.scene = scene
	s.profile = profile
	s.flows = nil
	s.flowIDs = nil
	s.dropped = 0
	s.inflightByClient = map[string]int{}
	s.droppedByClient = map[string]int{}
	s.unassignedDropped = 0
	s.flowClients = map[string]string{}
	s.clientScenarios = map[string]string{}
	s.knownClients = map[string]bool{}
	s.archiveErrorsByClient = map[string]string{}
	s.archiveError = ""
	s.interceptionFailures = nil
	s.interceptionOverflows = map[string]*InterceptionFailure{}
	s.droppedInterceptionFailures = 0
	return nil
}
func randomID() string {
	b := make([]byte, 12)
	// A silently-ignored short read would yield an all-zero ID that collides and
	// overwrites an earlier flow's archive. crypto/rand failing means the OS
	// entropy source is broken, so fail loudly rather than emit a degenerate ID.
	if _, err := rand.Read(b); err != nil {
		panic("vela: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// normalizedClientAddress keeps only the transport peer IP. The proxy never
// trusts Forwarded/X-Forwarded-For for device attribution.
func normalizedClientAddress(raw string) string {
	peer, err := netip.ParseAddrPort(raw)
	if err != nil {
		return ""
	}
	return peer.Addr().Unmap().String()
}
func (s *Service) request(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	s.mu.Lock()
	scene := s.scene
	registry := s.Registry
	profile := s.profile
	clientAddress := normalizedClientAddress(req.RemoteAddr)
	if scoped := s.clientScenarios[clientAddress]; scoped != "" {
		scene.ID = scoped
	}
	f := &Flow{ID: randomID(), ScenarioID: scene.ID, Method: req.Method, URL: req.URL.String(), StartedAt: time.Now().UTC().Format(time.RFC3339Nano), RequestComplete: req.Body == nil || req.Body == http.NoBody, RequestHeaders: req.Header.Clone(), Protocol: req.Proto, ClientAddress: clientAddress}
	if registry != nil {
		f.SchemaHash = registry.Hash
	}
	if len(s.flows) >= 256 {
		if evicted := s.flows[0]; evicted.ClientAddress != "" && s.knownClients[evicted.ClientAddress] {
			s.droppedByClient[evicted.ClientAddress]++
		} else {
			s.unassignedDropped++
		}
		s.flows = s.flows[1:]
		s.dropped++
	}
	f.RequestMetadata = registry.DecodeMetadata(req.Header, profile.MetadataTypes())
	s.flows = append(s.flows, f)
	s.flowIDs = append(s.flowIDs, f.ID)
	s.flowClients[f.ID] = clientAddress
	s.persist(f)
	s.inflight++
	if clientAddress != "" {
		s.inflightByClient[clientAddress]++
	}
	s.mu.Unlock()
	tx := &transaction{flow: f, registry: registry, profile: profile, clientAddress: clientAddress, grpc: strings.Contains(req.Header.Get("Content-Type"), "application/grpc"), method: req.URL.Path, requestEncoding: req.Header.Get("grpc-encoding")}
	if !tx.grpc {
		tx.requestEncoding = req.Header.Get("Content-Encoding")
	}
	ctx.UserData = tx
	// The MITM and HTTP/2 dispatch loops return immediately on an upstream
	// RoundTrip error WITHOUT calling OnResponse, so s.response never runs and the
	// in-flight slot would leak (unlike plaintext HTTP, where filterResponse(nil)
	// still runs and hits s.response's nil branch). Wrap the transport so a failed
	// forward releases the slot and records the failure on every path. Release is
	// idempotent, so the plaintext nil branch re-running is harmless.
	ctx.RoundTripper = goproxy.RoundTripperFunc(func(r *http.Request, _ *goproxy.ProxyCtx) (*http.Response, error) {
		res, err := s.Proxy.Tr.RoundTrip(r)
		if err != nil {
			s.mu.Lock()
			f.Error = err.Error()
			f.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
			s.persist(f)
			s.releaseInflight(tx)
			s.mu.Unlock()
		}
		return res, err
	})
	if req.Body != nil {
		tx.request = &captureReader{source: req.Body, limit: s.captureLimit, onEnd: func(b []byte, tr bool, e error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			f.RequestBytes = b
			f.Truncated = f.Truncated || tr
			if e != io.EOF {
				f.RequestError = e.Error()
				return
			}
			var err error
			f.RequestJSON, err = decode(registry, tx.grpc, tx.method, b, tx.requestEncoding, true)
			f.RequestComplete = !tr
			if err != nil {
				f.RequestError = err.Error()
			}
			s.persist(f)
		}}
		req.Body = tx.request
	}
	var requestWire []byte
	requestRead := false
	for _, r := range scene.Rules {
		if req.URL.Hostname() != r.Host || req.URL.Path != r.Path || req.Method != r.Method {
			continue
		}
		matchedQuery := true
		for key, value := range r.QueryFields {
			values := req.URL.Query()[key]
			if len(values) != 1 || values[0] != value {
				matchedQuery = false
				break
			}
		}
		if !matchedQuery {
			continue
		}
		if !requestRead && req.Body != nil && req.Body != http.NoBody {
			original := req.Body
			data, err := io.ReadAll(io.LimitReader(original, MaxMessage+1))
			original.Close()
			if err != nil || len(data) > MaxMessage {
				// This 413 is returned from OnRequest, but goproxy still runs
				// OnResponse (filterResponse) on any non-nil response, so s.response
				// wraps this body and its onEnd releases the slot. Decrementing here
				// too would release it twice (negative inflight). Just return.
				return req, goproxy.NewResponse(req, "text/plain", 413, "Mock request body could not be captured within its limit")
			}
			req.Body = io.NopCloser(bytes.NewReader(data))
			requestWire = data
			requestRead = true
		}
		if len(r.RequestFields) > 0 {
			if !tx.grpc {
				s.mu.Lock()
				f.Error = "gRPC request matcher received a different content type"
				s.mu.Unlock()
				return req, goproxy.NewResponse(req, "text/plain", 502, "Request identity unavailable")
			}
			match, err := registry.matchesRequest(tx.method, requestWire, tx.requestEncoding, r.RequestFields)
			if err != nil {
				s.mu.Lock()
				f.Error = "request matching failed: " + err.Error()
				s.mu.Unlock()
				return req, goproxy.NewResponse(req, "text/plain", 502, "Request identity unavailable")
			}
			if !match {
				continue
			}
		}
		if !standardMode(r.Mode) {
			requestJSON, decodeErr := decode(nil, false, "", requestWire, tx.requestEncoding, true)
			handled, matched, matchErr := tx.profile.MatchRule(r, requestJSON)
			if decodeErr != nil || matchErr != nil || !handled || !matched {
				continue
			}
		}
		if r.Mode == "overlay" || r.Mode == "pb_patch" || r.Mode == "json_patch" {
			copy := r
			tx.overlay = &copy
			return req, nil
		}
		s.mu.Lock()
		f.RuleID = r.ID
		s.mu.Unlock()
		select {
		case <-time.After(time.Duration(r.DelayMS) * time.Millisecond):
		case <-req.Context().Done():
			return req, goproxy.NewResponse(req, "text/plain", 499, "cancelled")
		}
		headers := http.Header{}
		for k, v := range r.Headers {
			headers.Set(k, v)
		}
		trailers := http.Header{}
		for k, v := range r.Trailers {
			trailers.Set(k, v)
		}
		body := r.encoded
		if r.Protocol == "grpc" {
			headers.Set("Content-Type", "application/grpc")
			headers.Del("grpc-encoding")
			trailers.Set("grpc-status", fmt.Sprint(r.GRPCStatus))
			if r.GRPCStatus != 0 {
				body = nil
			}
		} else {
			headers.Set("Content-Type", "application/json")
		}
		return req, &http.Response{StatusCode: r.Status, Status: fmt.Sprintf("%d %s", r.Status, http.StatusText(r.Status)), Header: headers, Trailer: trailers, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: -1, Request: req}
	}
	for _, host := range scene.StrictHosts {
		if req.URL.Hostname() == host {
			return req, goproxy.NewResponse(req, "application/json", 502, `{"error":"required_mock_not_matched"}`)
		}
	}
	return req, nil
}
func decode(r *Registry, grpc bool, method string, b []byte, enc string, request bool) (json.RawMessage, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if grpc {
		return r.Decode(method, b, enc, request)
	}
	if enc != "" && enc != "identity" {
		var reader io.Reader
		switch strings.ToLower(strings.TrimSpace(enc)) {
		case "gzip":
			gz, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil, err
			}
			defer gz.Close()
			reader = gz
		case "deflate":
			zr, err := zlib.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil, err
			}
			defer zr.Close()
			reader = zr
		case "br":
			reader = brotli.NewReader(bytes.NewReader(b))
		default:
			return nil, fmt.Errorf("unsupported HTTP content encoding: %s", enc)
		}
		decoded, err := io.ReadAll(io.LimitReader(reader, 8*1024*1024+1))
		if err != nil {
			return nil, err
		}
		if len(decoded) > 8*1024*1024 {
			return nil, fmt.Errorf("decoded HTTP body exceeds limit")
		}
		b = decoded
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("body is not JSON")
	}
	return json.RawMessage(b), nil
}
func (s *Service) response(res *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	tx, ok := ctx.UserData.(*transaction)
	if !ok {
		return res
	}
	f := tx.flow
	if res == nil {
		s.mu.Lock()
		f.Error = fmt.Sprint(ctx.Error)
		f.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
		s.persist(f)
		s.releaseInflight(tx)
		s.mu.Unlock()
		return res
	}
	if s.captureWebSocket(res, tx) {
		return res
	}
	if tx.overlay != nil {
		if tx.overlay.Mode == "pb_patch" {
			res = s.patchPBResponse(res, tx, ctx)
		} else if tx.overlay.Mode == "json_patch" {
			res = s.patchJSONResponse(res, tx, ctx)
		} else {
			res = s.overlayResponse(res, tx, ctx)
		}
	}
	s.mu.Lock()
	f.Status = res.StatusCode
	f.ResponseHeaders = res.Header.Clone()
	f.ContentType = res.Header.Get("Content-Type")
	s.mu.Unlock()
	source := res.Body
	if source == nil {
		source = io.NopCloser(bytes.NewReader(nil))
	}
	isgrpc := strings.Contains(res.Header.Get("Content-Type"), "application/grpc")
	res.Body = &captureReader{source: source, limit: s.captureLimit, onEnd: func(b []byte, tr bool, e error) {
		encoding := res.Header.Get("grpc-encoding")
		if !isgrpc {
			encoding = res.Header.Get("Content-Encoding")
		}
		decoded, decodeErr := decode(tx.registry, isgrpc, tx.method, b, encoding, false)
		s.mu.Lock()
		defer s.mu.Unlock()
		f.ResponseBytes = b
		f.ResponseJSON = decoded
		f.Truncated = f.Truncated || tr
		f.Trailers = res.Trailer.Clone()
		metadataHeaders := res.Header.Clone()
		for key, values := range res.Trailer {
			metadataHeaders[key] = values
		}
		f.ResponseMetadata = tx.registry.DecodeMetadata(metadataHeaders, tx.profile.MetadataTypes())
		f.GRPCStatus = res.Trailer.Get("grpc-status")
		if f.GRPCStatus == "" {
			f.GRPCStatus = res.Header.Get("grpc-status")
		}
		f.Complete = e == io.EOF && !f.Truncated
		f.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if e != io.EOF {
			f.Error = e.Error()
		}
		if decodeErr != nil {
			f.DecodeError = decodeErr.Error()
		}
		if isgrpc && f.GRPCStatus == "" {
			f.Complete = false
			f.Error = "missing gRPC completion status"
		}
		s.persist(f)
		s.releaseInflight(tx)
	}}
	return res
}
func (s *Service) Snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.flows)
	var flows []Flow
	json.Unmarshal(b, &flows)
	return map[string]any{"flows": flows, "inflight": s.inflight, "droppedFlows": s.dropped, "scenarioId": s.scene.ID, "archiveError": s.archiveError, "interceptionFailures": s.interceptionSnapshot(), "droppedInterceptionFailures": s.droppedInterceptionFailures}
}

func cloneFlows(input []*Flow, client string) []Flow {
	selected := make([]*Flow, 0, len(input))
	for _, flow := range input {
		if client == "" || flow.ClientAddress == client {
			selected = append(selected, flow)
		}
	}
	b, _ := json.Marshal(selected)
	var flows []Flow
	_ = json.Unmarshal(b, &flows)
	return flows
}

func normalizeScopeClient(client string) (string, error) {
	address, err := netip.ParseAddr(client)
	if err != nil || address.Zone() != "" || address.IsUnspecified() || address.IsMulticast() {
		return "", fmt.Errorf("client scope requires one exact unicast IP address")
	}
	return address.Unmap().String(), nil
}

func (s *Service) SetClientScenario(rawClient, scenarioID string) error {
	client, err := normalizeScopeClient(rawClient)
	if err != nil {
		return err
	}
	if scenarioID != "" {
		if len(scenarioID) > 160 {
			return fmt.Errorf("client scenario identity is too long")
		}
		for _, char := range scenarioID {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '.' || char == '-') {
				return fmt.Errorf("client scenario identity is invalid")
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflightByClient[client] > 0 {
		return fmt.Errorf("active client requests prevent scenario scope changes")
	}
	if scenarioID == "" {
		delete(s.clientScenarios, client)
	} else {
		if s.clientScenarios[client] == scenarioID {
			return nil
		}
		keptFlows := s.flows[:0]
		for _, flow := range s.flows {
			if flow.ClientAddress == client {
				continue
			}
			keptFlows = append(keptFlows, flow)
		}
		s.flows = keptFlows
		evicted := make(map[string]bool)
		for _, id := range s.flowIDs[:min(s.dropped, len(s.flowIDs))] {
			evicted[id] = true
		}
		keptIDs := s.flowIDs[:0]
		removedEvicted := 0
		for _, id := range s.flowIDs {
			if s.flowClients[id] != client {
				keptIDs = append(keptIDs, id)
			} else {
				if evicted[id] {
					removedEvicted++
				}
				delete(s.flowClients, id)
			}
		}
		s.flowIDs = keptIDs
		s.dropped -= removedEvicted
		if !s.knownClients[client] {
			s.unassignedDropped -= removedEvicted
		}
		delete(s.droppedByClient, client)
		keptFailures := s.interceptionFailures[:0]
		for _, failure := range s.interceptionFailures {
			if failure.ClientAddress != client {
				keptFailures = append(keptFailures, failure)
			}
		}
		s.interceptionFailures = keptFailures
		if overflow := s.interceptionOverflows[client]; overflow != nil {
			s.droppedInterceptionFailures -= overflow.Count
			delete(s.interceptionOverflows, client)
		}
		delete(s.archiveErrorsByClient, client)
		s.clientScenarios[client] = scenarioID
		s.knownClients[client] = true
	}
	return nil
}

// SnapshotForClient is the evidence boundary used when several physical
// devices share one LAN listener and immutable scenario. It excludes other
// registered peers at the source rather than asking report code to guess.
func (s *Service) SnapshotForClient(rawClient string, full bool) (map[string]any, error) {
	client, err := normalizeScopeClient(rawClient)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	flows := cloneFlows(s.flows, client)
	unassigned := s.unassignedDropped
	for _, flow := range s.flows {
		if flow.ClientAddress == "" || !s.knownClients[flow.ClientAddress] {
			unassigned++
		}
	}
	selectedMissing := s.droppedByClient[client]
	missing := selectedMissing + unassigned
	archiveError := s.archiveErrorsByClient[client]
	for peer, failure := range s.archiveErrorsByClient {
		if !s.knownClients[peer] {
			archiveError = failure
		}
	}
	if full && selectedMissing > 0 {
		archived := make([]Flow, 0, selectedMissing)
		unavailable := 0
		present := make(map[string]struct{}, len(flows))
		for i := range flows {
			present[flows[i].ID] = struct{}{}
		}
		for _, id := range s.flowIDs {
			if s.flowClients[id] != client {
				continue
			}
			if _, ok := present[id]; ok {
				continue
			}
			var flow Flow
			b, readErr := os.ReadFile(filepath.Join(s.archiveDir, "flow_"+id+".json"))
			if s.archiveDir == "" || readErr != nil || json.Unmarshal(b, &flow) != nil || flow.ID != id || flow.ClientAddress != client {
				unavailable++
				continue
			}
			archived = append(archived, flow)
		}
		flows = append(archived, flows...)
		missing = unavailable + unassigned
		if unavailable > 0 {
			archiveError = "scoped evicted flow archive unavailable or invalid"
		}
	}
	failures, unassignedFailures := s.interceptionSnapshotForClient(client)
	droppedFailures := unassignedFailures
	return map[string]any{
		"flows": flows, "inflight": s.inflightByClient[client], "droppedFlows": missing,
		"scenarioId": func() string {
			if scoped := s.clientScenarios[client]; scoped != "" {
				return scoped
			}
			return s.scene.ID
		}(), "archiveError": archiveError,
		"observedRequestsComplete": full && missing == 0 && archiveError == "" && droppedFailures == 0,
		"interceptionFailures":     failures, "droppedInterceptionFailures": droppedFailures,
		"clientAddress": client, "unattributedFlows": unassigned,
	}, nil
}

// SnapshotFull uses one lock boundary for membership and body state. Archive
// reads outside this boundary can otherwise include requests newer than /flows.
func (s *Service) SnapshotFull() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	flows := make([]Flow, 0, len(s.flowIDs))
	missing := 0
	archiveError := s.archiveError
	for _, id := range s.flowIDs[:s.dropped] {
		var f Flow
		b, err := os.ReadFile(filepath.Join(s.archiveDir, "flow_"+id+".json"))
		if s.archiveDir == "" || err != nil || json.Unmarshal(b, &f) != nil || f.ID != id {
			missing++
			archiveError = "evicted flow archive unavailable or invalid"
			continue
		}
		flows = append(flows, f)
	}
	b, _ := json.Marshal(s.flows)
	var live []Flow
	json.Unmarshal(b, &live)
	flows = append(flows, live...)
	return map[string]any{"flows": flows, "inflight": s.inflight, "droppedFlows": missing, "scenarioId": s.scene.ID, "archiveError": archiveError, "observedRequestsComplete": missing == 0 && archiveError == "", "interceptionFailures": s.interceptionSnapshot(), "droppedInterceptionFailures": s.droppedInterceptionFailures}
}

func JSONEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// SetArchive is called before the proxy listener starts. All flows are persisted,
// including those evicted from the bounded live view. Bodies retain explicit limits.
func (s *Service) SetArchive(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	s.archiveDir = dir
	return nil
}
func (s *Service) persist(f *Flow) {
	if s.archiveDir == "" {
		return
	}
	b, err := json.Marshal(f)
	if err == nil {
		name := filepath.Join(s.archiveDir, "flow_"+f.ID+".json")
		err = os.WriteFile(name+".tmp", b, 0600)
		if err == nil {
			err = os.Rename(name+".tmp", name)
		}
	}
	if err != nil {
		s.recordArchiveError(f.ClientAddress, "flow archive could not be persisted")
	}
}

// Archive failures from a known peer affect its evidence only. Missing source
// attribution remains conservative for every consumer of the shared listener.
// Callers hold s.mu, like persist and the interception recorder.
func (s *Service) recordArchiveError(client, message string) {
	s.archiveError = message
	s.archiveErrorsByClient[client] = message
}

func (s *Service) Decode(method string, b []byte, encoding string, request bool) (json.RawMessage, error) {
	s.mu.Lock()
	registry := s.Registry
	s.mu.Unlock()
	return registry.Decode(method, b, encoding, request)
}
