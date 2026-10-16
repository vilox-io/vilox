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
	Enabled       *bool                      `json:"enabled,omitempty"`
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
	CaptureGeneration     uint64 `json:"captureGeneration"`
	ConfigurationRevision uint64 `json:"configurationRevision"`
	ScopeGeneration       uint64 `json:"scopeGeneration"`
	active                bool
	WebSocketFrames       []WebSocketFrame `json:"webSocketFrames,omitempty"`
	StreamState           string           `json:"streamState,omitempty"`
	DroppedFrames         int              `json:"droppedFrames,omitempty"`
	RequestMetadata       map[string]any   `json:"requestMetadata,omitempty"`
	ResponseMetadata      map[string]any   `json:"responseMetadata,omitempty"`
	RequestHeaders        http.Header      `json:"requestHeaders,omitempty"`
	ResponseHeaders       http.Header      `json:"responseHeaders,omitempty"`
	ContentType           string           `json:"contentType,omitempty"`
	Protocol              string           `json:"protocol,omitempty"`
	DecodeError           string           `json:"decodeError,omitempty"`
	ClientAddress         string           `json:"clientAddress,omitempty"`
	ID                    string           `json:"id"`
	ScenarioID            string           `json:"scenarioId"`
	SchemaHash            string           `json:"schemaHash,omitempty"`
	RuleID                string           `json:"ruleId,omitempty"`
	Method                string           `json:"method"`
	URL                   string           `json:"url"`
	StartedAt             string           `json:"startedAt"`
	EndedAt               string           `json:"endedAt,omitempty"`
	Status                int              `json:"status"`
	GRPCStatus            string           `json:"grpcStatus,omitempty"`
	Trailers              http.Header      `json:"trailers,omitempty"`
	UpstreamBytes         []byte           `json:"upstreamBytes,omitempty"`
	AppliedPatches        []PBPatch        `json:"appliedPatches,omitempty"`
	PatchSkipped          string           `json:"patchSkipped,omitempty"`
	UpstreamJSON          json.RawMessage  `json:"upstreamJson,omitempty"`
	UpstreamSHA256        string           `json:"upstreamSha256,omitempty"`
	RequestJSON           json.RawMessage  `json:"requestJson,omitempty"`
	RequestComplete       bool             `json:"requestComplete"`
	RequestError          string           `json:"requestError,omitempty"`
	ResponseJSON          json.RawMessage  `json:"responseJson,omitempty"`
	RequestBytes          []byte           `json:"requestBytes,omitempty"`
	ResponseBytes         []byte           `json:"responseBytes,omitempty"`
	Error                 string           `json:"error,omitempty"`
	Truncated             bool             `json:"truncated"`
	Complete              bool             `json:"complete"`
}
type Service struct {
	evidence                    *EvidenceStore
	peerSessions                map[string]*PeerSession
	sessionsMu                  sync.Mutex
	preparedScenes              map[string]preparedScene
	generation                  uint64
	configurationRevision       uint64
	clientGenerations           map[string]uint64
	historyArchiveError         string
	clientScenes                map[string]Scene
	clientProfiles              map[string]ProtocolProfile
	archiveDir                  string
	archiveError                string
	archiveErrorsByClient       map[string]string
	mu                          sync.Mutex
	Registry                    *Registry
	scene                       Scene
	flows                       []*Flow
	inflight                    int
	inflightByClient            map[string]int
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
// bypasses OnResponse entirely. These counters describe all retained requests;
// configuration changes do not reset them or wait on them. Callers hold s.mu.
func (s *Service) releaseInflight(tx *transaction) {
	if tx.released {
		return
	}
	tx.released = true
	tx.flow.active = false
	if s.evidence != nil && tx.flow.StreamState != "open" {
		for i, f := range s.flows {
			if f == tx.flow {
				s.flows = append(s.flows[:i], s.flows[i+1:]...)
				break
			}
		}
	}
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
	s := &Service{captureLimit: 1 << 20, profiles: RegisterProfiles(profiles...), profile: core, inflightByClient: map[string]int{}, connectClients: map[uint16]connectClient{}, clientScenarios: map[string]string{}, knownClients: map[string]bool{}, archiveErrorsByClient: map[string]string{}, interceptionOverflows: map[string]*InterceptionFailure{}, clientGenerations: map[string]uint64{}, clientScenes: map[string]Scene{}, clientProfiles: map[string]ProtocolProfile{}}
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
	if len(s.peerSessions) > 0 {
		return fmt.Errorf("active network sessions own the schema binding")
	}
	if s.Registry != nil && registry.Hash != s.Registry.Hash {
		scenes := []Scene{s.scene}
		for _, scene := range s.clientScenes {
			scenes = append(scenes, scene)
		}
		for _, scene := range scenes {
			for _, rule := range scene.Rules {
				if rule.Protocol == "grpc" && (rule.Enabled == nil || *rule.Enabled) {
					return fmt.Errorf("deactivate gRPC rules before changing their schema")
				}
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
	if len(s.peerSessions) > 0 {
		return fmt.Errorf("active network sessions prevent global activation")
	}
	prepared, profile, err := s.prepareSceneLocked(scene)
	if err != nil {
		return err
	}
	s.generation++
	if s.evidence != nil {
		s.interceptionFailures = nil
		s.interceptionOverflows = map[string]*InterceptionFailure{}
	}
	s.configurationRevision++
	s.scene, s.profile = prepared, profile
	if s.archiveError != "" {
		s.historyArchiveError = s.archiveError
	}
	s.archiveError = ""
	s.archiveErrorsByClient = map[string]string{}
	return nil
}

// All validation and encoding finish before the active configuration changes.
// Each request keeps its own scene, profile and descriptor snapshot.
func (s *Service) prepareSceneLocked(scene Scene) (Scene, ProtocolProfile, error) {
	return PrepareScene(scene, s.Registry, s.profiles)
}

func randomID() string {
	b := make([]byte, 12)
	// A silently-ignored short read would yield an all-zero ID that collides and
	// overwrites an earlier flow's archive. crypto/rand failing means the OS
	// entropy source is broken, so fail loudly rather than emit a degenerate ID.
	if _, err := rand.Read(b); err != nil {
		panic("vilox: crypto/rand unavailable: " + err.Error())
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
	if configured, ok := s.clientScenes[clientAddress]; ok {
		scene, profile = configured, s.clientProfiles[clientAddress]
	}
	if scoped := s.clientScenarios[clientAddress]; scoped != "" {
		scene.ID = scoped
	}
	f := &Flow{ConfigurationRevision: s.configurationRevision, CaptureGeneration: s.generation, ScopeGeneration: s.clientGenerations[clientAddress], active: true, ID: randomID(), ScenarioID: scene.ID, Method: req.Method, URL: req.URL.String(), StartedAt: time.Now().UTC().Format(time.RFC3339Nano), RequestComplete: req.Body == nil || req.Body == http.NoBody, RequestHeaders: req.Header.Clone(), Protocol: req.Proto, ClientAddress: clientAddress}
	if registry != nil {
		f.SchemaHash = registry.Hash
	}
	f.RequestMetadata = registry.DecodeMetadata(req.Header, profile.MetadataTypes())
	s.flows = append(s.flows, f)
	commit := s.stageFlow(f)
	s.inflight++
	if clientAddress != "" {
		s.inflightByClient[clientAddress]++
	}
	s.mu.Unlock()
	commit()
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
			s.releaseInflight(tx)
			commit := s.stageFlow(f)
			s.mu.Unlock()
			commit()
		}
		return res, err
	})
	if req.Body != nil {
		tx.request = &captureReader{source: req.Body, limit: s.captureLimit, onEnd: func(b []byte, tr bool, e error) {
			s.mu.Lock()
			defer func() { commit := s.stageFlow(f); s.mu.Unlock(); commit() }()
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
		}}
		req.Body = tx.request
	}
	var requestWire []byte
	requestRead := false
	for _, r := range scene.Rules {
		if r.Enabled != nil && !*r.Enabled {
			continue
		}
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
		s.releaseInflight(tx)
		commit := s.stageFlow(f)
		s.mu.Unlock()
		commit()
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
		defer func() { commit := s.stageFlow(f); s.mu.Unlock(); commit() }()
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
		s.releaseInflight(tx)
	}}
	return res
}
func (s *Service) Snapshot() map[string]any { return s.snapshotCurrent("", false) }

func cloneFlows(input []*Flow, client string) []Flow {
	flows := make([]Flow, 0, len(input))
	for _, f := range input {
		if client == "" || f.ClientAddress == client {
			copy := *f
			copy.WebSocketFrames = append([]WebSocketFrame(nil), f.WebSocketFrames...)
			flows = append(flows, copy)
		}
	}
	return flows
}

// Configuration and evidence have separate locks. The commit watermark is a
// durability barrier; JSON body work never blocks Mock activation.
func (s *Service) snapshotCurrent(client string, full bool) map[string]any {
	s.mu.Lock()
	generation := s.generation
	scopes := map[string]uint64{}
	for peer, scope := range s.clientGenerations {
		scopes[peer] = scope
	}
	known := map[string]bool{}
	for peer, value := range s.knownClients {
		known[peer] = value
	}
	current, _ := s.currentFlows()
	flows := cloneFlows(current, client)
	scene := s.sceneForClient(client)
	scenario := scene.ID
	if scoped := s.clientScenarios[client]; scoped != "" {
		scenario = scoped
	}
	archiveError := s.archiveError
	failures := s.interceptionSnapshot()
	droppedFailures := s.currentDroppedFailures()
	endpoints := s.globalRuleEndpoints()
	if client != "" {
		archiveError = s.archiveErrorsByClient[client]
		for peer, failure := range s.archiveErrorsByClient {
			if !known[peer] {
				archiveError = failure
			}
		}
		failures, droppedFailures = s.interceptionSnapshotForClient(client)
		endpoints = ruleEndpoints(scene)
	}
	evidence := s.evidence
	var watermark uint64
	if evidence != nil {
		watermark = evidence.watermark()
	}
	s.mu.Unlock()
	unassigned := 0
	if evidence != nil {
		evidence.barrier(watermark)
		var err error
		flows, err = evidence.read(generation, scopes, client, false, full)
		if err != nil {
			archiveError = "indexed flow evidence could not be read"
		}
		if client != "" {
			if failure := evidence.failure(generation, scopes[client], client); failure != "" {
				archiveError = failure
			}
		}

		if failure := evidence.windowFailure(generation, scopes, known, client); failure != "" {
			archiveError = failure
		}
	}
	if client != "" {
		if evidence != nil {
			var err error
			unassigned, err = evidence.unknownCount(generation, scopes, known)
			if err != nil {
				archiveError = "unknown-peer evidence could not be read"
			}
		} else {
			for _, flow := range current {
				if !known[flow.ClientAddress] {
					unassigned++
				}
			}
		}
	}

	inflight := 0
	for _, flow := range flows {
		if flow.active {
			inflight++
		}
	}
	result := map[string]any{"flows": flows, "inflight": inflight, "droppedFlows": unassigned, "scenarioId": scenario, "archiveError": archiveError, "observedRequestsComplete": full && archiveError == "" && unassigned == 0 && droppedFailures == 0, "interceptionFailures": failures, "droppedInterceptionFailures": droppedFailures, "ruleEndpoints": endpoints, "captureGeneration": generation}
	if client != "" {
		result["clientAddress"] = client
		result["scopeGeneration"] = scopes[client]
		result["unattributedFlows"] = unassigned
	}
	return result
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
	if s.peerSessions[client] != nil {
		return fmt.Errorf("peer configuration is session-owned")
	}
	if s.clientScenarios[client] == scenarioID {
		return nil
	}
	s.resetClientWindow(client)
	if scenarioID == "" {
		delete(s.clientScenarios, client)
	} else {
		s.clientScenarios[client] = scenarioID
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
	return s.snapshotCurrent(client, full), nil
}
func (s *Service) SnapshotFull() map[string]any { return s.snapshotCurrent("", true) }

// Install before accepting traffic. Every process receives a new durable epoch;
// a restart never relabels historical flows into a new evidence window.
func (s *Service) SetEvidence(file string) error {
	evidence, epoch, err := OpenEvidenceStore(file)
	if err != nil {
		return err
	}
	s.evidence = evidence
	s.generation = epoch
	return nil
}
func (s *Service) CloseEvidence() error {
	if s.evidence != nil {
		return s.evidence.close()
	}
	return nil
}
func (s *Service) stageFlow(f *Flow) func() {
	copy := *f
	copy.WebSocketFrames = append([]WebSocketFrame(nil), f.WebSocketFrames...)
	if s.evidence != nil {
		return s.evidence.reserve(copy, s.archiveDir)
	}
	archive := s.archiveDir
	return func() {
		if archive == "" {
			return
		}
		raw, err := json.Marshal(copy)
		if err == nil {
			err = atomicEvidenceFile(filepath.Join(archive, "flow_"+copy.ID+".json"), raw)
		}
		if err != nil {
			s.mu.Lock()
			if s.currentFlow(&copy) {
				s.recordArchiveError(copy.ClientAddress, "flow archive could not be persisted")
			} else {
				s.historyArchiveError = "historical flow archive could not be persisted"
			}
			s.mu.Unlock()
		}
	}

}

func JSONEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// SetArchive enables persistence before the proxy listener starts. Request count
// is unbounded in memory with or without an archive; bodies retain explicit limits.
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
		if s.currentFlow(f) {
			s.recordArchiveError(f.ClientAddress, "flow archive could not be persisted")
		} else {
			s.historyArchiveError = "historical flow archive could not be persisted"
		}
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
