package netplane

import (
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Rule and Session are generated protocol DTOs; netplane owns lifecycle and runtime state, never a parallel wire schema.
type Rule = contracts.NetworkRule
type Session = contracts.NetworkSession

type editError struct {
	Session Session
	Cause   error
}

func (e *editError) Error() string { return e.Cause.Error() }
func (e *editError) Unwrap() error { return e.Cause }

// ApplyError retains the known per-target outcome when its final receipt could
// not be stored. It is not permission to repeat any already committed edit.
type ApplyError struct {
	Receipt map[string]any
	Cause   error
}

func (e *ApplyError) Error() string { return "NETWORK_APPLY_RECEIPT_NOT_DURABLE" }
func (e *ApplyError) Unwrap() error { return e.Cause }

type runtimeBinding struct {
	admission sync.Mutex
	Active    atomic.Int64
	Info      contracts.Binding
	Rules     []Rule
	Ready     chan struct{}
	Transport *http.Transport
	ctx       context.Context
	cancel    context.CancelFunc
}

func (b *runtimeBinding) enter() bool {
	b.admission.Lock()
	defer b.admission.Unlock()
	if b.ctx.Err() != nil {
		return false
	}
	b.Active.Add(1)
	return true
}

func (b *runtimeBinding) stop() {
	b.admission.Lock()
	b.cancel()
	b.admission.Unlock()
}

type listener struct {
	workspaceID   string
	deviceID      string
	sourceAddress string
	pending       []*runtimeBinding
	session       Session
	server        *http.Server
	net           net.Listener
	current       *runtimeBinding
	conns         map[*boundConn]bool
	CA            *CA
	serveDone     chan struct{}
	closing       bool
	retiring      bool
	closeResult   *sessionClose
	endpoints     map[string]*attemptEndpoint
}
type Netplane struct {
	DB            *store.Store
	Evidence      *evidence.Store
	Privacy       *privacy.Privacy
	Routes        *proxyroute.Manager
	mu            sync.Mutex
	listeners     map[string]*listener
	drain         time.Duration
	captureMemory *captureMemory
	shuttingDown  bool
	cursorKey     [32]byte
}

func New(s *store.Store, e *evidence.Store, p *privacy.Privacy) *Netplane {
	n := &Netplane{DB: s, Evidence: e, Privacy: p, listeners: map[string]*listener{}, drain: 5 * time.Second,
		captureMemory: newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes)}
	if _, err := rand.Read(n.cursorKey[:]); err != nil {
		panic(err)
	}
	return n
}
func ValidateRules(ctx context.Context, rules []Rule) error {
	ids := map[string]bool{}
	for _, r := range rules {
		if err := contracts.Validate("NetworkRule", r); err != nil {
			return errors.New("INVALID_NETWORK_RULE")
		}
		if r.ID == "" || ids[r.ID] {
			return errors.New("rule IDs must be unique and nonempty")
		}
		ids[r.ID] = true
		headerNames := map[string]bool{}
		for key, values := range r.Headers {
			if !httpguts.ValidHeaderFieldName(key) {
				return errors.New("invalid rule header name")
			}
			for _, value := range values {
				if !httpguts.ValidHeaderFieldValue(value) || textproto.TrimString(value) != value {
					return errors.New("invalid or noncanonical rule header value")
				}
			}
			name := strings.ToLower(key)
			if headerNames[name] {
				return errors.New("duplicate case-insensitive rule header")
			}
			headerNames[name] = true
			if name == "grpc-encoding" && len(values) != 1 {
				return errors.New("gRPC encoding requires one header value")
			}
		}
		if r.DelayMs < 0 || r.DelayMs > 60000 {
			return errors.New("rule delay outside budget")
		}
		switch r.Action {
		case "mock", "pass", "error", "patch", "jsonPatch":
		default:
			return errors.New("unsupported rule action")
		}
		if r.Action == "mock" && (r.Status < 200 || r.Status > 599) {
			return errors.New("invalid mock status")
		}
		if r.OnError != "" && r.OnError != "failClosed" && r.OnError != "passThrough" {
			return errors.New("invalid rule error strategy")
		}
		if r.Direction != "" && r.Direction != "request" && r.Direction != "response" {
			return errors.New("invalid patch direction")
		}
		if err := validateGRPCMock(r); err != nil {
			return err
		}
		if r.Action == "jsonPatch" {
			if err := validateJSONPatchRule(r); err != nil {
				return err
			}
		} else if len(r.JsonPatches) > 0 {
			return errors.New("JSON_PATCH_ACTION_REQUIRED")
		}
		if r.Action == "mock" {
			if _, err := mockBody(ctx, r); err != nil {
				return err
			}
		}
		if r.Action == "patch" {
			if r.MessageType == "" || len(r.Patches) == 0 {
				return errors.New("typed patch requires message type and operations")
			}
			if _, e := CompileProto(ctx, r.SchemaSources, r.SchemaRoots); e != nil {
				return e
			}
		}
	}
	return nil
}
func (n *Netplane) Open(ctx context.Context, s Session) (Session, error) {
	return n.open(ctx, s, nil)
}

func rulesHash(rules []Rule) string {
	raw, _ := json.Marshal(rules)
	return privacy.Hash(raw)
}
func (n *Netplane) open(ctx context.Context, s Session, expected *int64) (Session, error) {
	if e := ValidateRules(ctx, s.Rules); e != nil {
		return s, e
	}
	host, _, e := net.SplitHostPort(s.Address)
	if e != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsMulticast() {
		return s, errors.New("select an explicit listen IP/address")
	}
	if net.ParseIP(s.SourceAddress) == nil {
		return s, errors.New("source IP required; source filtering is route evidence only")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown {
		return s, errors.New("NETWORK_STOPPING")
	}
	if _, ok := n.listeners[s.DeviceID]; ok {
		return s, errors.New("NETWORK_BUSY")
	}
	ca, e := EnsureCA(n.Privacy.Keys, s.WorkspaceID)
	if e != nil {
		return s, e
	}
	ln, e := net.Listen("tcp", s.Address)
	if e != nil {
		return s, fmt.Errorf("configured endpoint unavailable; no alternate endpoint selected: %w", e)
	}
	s.Address = ln.Addr().String()
	if s.SessionID == "" {
		s.SessionID = store.ID("net")
	}
	if s.Generation == "" {
		s.Generation = "1"
	}
	s.State = "active"
	s.RulesHash = rulesHash(s.Rules)
	l := &listener{workspaceID: s.WorkspaceID, deviceID: s.DeviceID, sourceAddress: s.SourceAddress, session: s, net: ln, conns: map[*boundConn]bool{}, CA: ca, serveDone: make(chan struct{}), endpoints: map[string]*attemptEndpoint{}}
	b := n.newBinding(s.DeviceID, s.SessionID, s.SessionID, "manual", s.Rules, s.Generation)
	if s.MockSetID != "" && s.MockRevision != "" {
		b.Info.MockSetID = s.MockSetID
		b.Info.MockRevision = s.MockRevision
	}
	b.Info.State = "active"
	b.Info.Ready = true
	close(b.Ready)
	l.current = b
	s.BindingID = b.Info.BindingID
	l.session = s
	l.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.handle(l, w, r) }), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, boundKey{}, c.(*boundConn))
	}, ConnState: func(c net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			if b, ok := c.(*boundConn); ok {
				n.mu.Lock()
				delete(l.conns, b)
				n.mu.Unlock()
			}
		}
	}}
	resource := bindingResource(b.Info)
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: expected}, {Kind: "binding", ID: b.Info.BindingID, Workspace: s.WorkspaceID, Value: b.Info}, {Kind: "closure", ID: resource.ResourceID, Workspace: s.WorkspaceID, Value: resource}}, "network.opened", s.SessionID, nil); e != nil {
		ln.Close()
		return s, e
	}
	n.listeners[s.DeviceID] = l
	go func() {
		defer close(l.serveDone)
		_ = l.server.Serve(&boundListener{Listener: ln, n: n, l: l})
	}()
	return s, nil
}
func (n *Netplane) newBinding(device, session, owner, scope string, rules []Rule, revision string) *runtimeBinding {
	raw, _ := json.Marshal(rules)
	ctx, cancel := context.WithCancel(context.Background())
	ruleRevision := rulesHash(rules)
	mockSet := "mockset:" + privacy.Hash([]byte(scope + ":" + ruleRevision))[:16]
	return &runtimeBinding{Info: contracts.Binding{BindingID: store.ID("binding"), SessionID: session, DeviceID: device, OwnerID: owner, OwnerScope: scope, ScopeHash: privacy.Hash(raw), Revision: revision, MockSetID: mockSet, MockRevision: ruleRevision, State: "prepared", AcceptedAt: store.Now()}, Rules: append([]Rule{}, rules...), Ready: make(chan struct{}), Transport: &http.Transport{Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, MaxConnsPerHost: 8, MaxIdleConns: 32, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, ctx: ctx, cancel: cancel}
}

// ActivateRun consumes the exact session granted at admission. A listener that
// appears later is never a grant, even when it happens to use the same device.
func (n *Netplane) ActivateRun(ctx context.Context, workspace, device, owner, sessionID, attemptID string, client contracts.NetworkEndpointClient, rules []Rule) (contracts.Binding, error) {
	if workspace == "" || owner == "" || sessionID == "" || attemptID == "" || client.DefinitionHash == "" || client.ClientGeneration == "" {
		return contracts.Binding{}, errors.New("NETWORK_NOT_ADMITTED")
	}
	if err := n.DB.DispatchError(); err != nil {
		return contracts.Binding{}, err
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return contracts.Binding{}, err
	}
	endpoint, err := n.ensureAttemptEndpoint(ctx, workspace, device, owner, sessionID, attemptID, client)
	if err != nil {
		return contracts.Binding{}, err
	}
	return n.activate(ctx, workspace, device, owner, "run", sessionID, attemptID, rules, nil, nil, endpoint)
}
func (n *Netplane) activate(ctx context.Context, workspace, device, owner, scope, sessionID, revision string, rules []Rule, expected *Session, guard func(contracts.Binding) ([]store.Doc, error), endpoint *attemptEndpoint) (info contracts.Binding, err error) {
	if err = n.DB.DispatchError(); err != nil {
		return info, err
	}
	if e := ValidateRules(ctx, rules); e != nil {
		return info, e
	}
	n.mu.Lock()
	l := n.listeners[device]
	if n.shuttingDown || !listenerLive(l) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_NOT_CONFIGURED")
	}
	if l.session.SessionID != sessionID || l.session.WorkspaceID != workspace || scope == "manual" && sessionID != owner {
		n.mu.Unlock()
		return info, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		n.mu.Unlock()
		return info, err
	}
	// Reject an obsolete resume before planning a producer or draining any
	// connection. Rule generation alone does not change on borrow/restore.
	if expected != nil && !sameSessionControl(session, *expected) {
		n.mu.Unlock()
		return info, store.ErrConflict
	}
	if scope == "run" && (session.DeviceID != device || session.State != "paused" || session.BorrowedBy != owner ||
		l.current != nil && (l.current.Info.OwnerScope != "run" || l.current.Info.OwnerID != owner)) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_RUN_ADMISSION_CHANGED")
	}
	if l.current != nil && l.current.Info.State == "prepared" {
		n.mu.Unlock()
		return info, errors.New("ACTIVATION_BUSY")
	}
	if endpoint != nil && (l.endpoints[endpoint.info.AttemptID] != endpoint || endpoint.closing || endpoint.info.State != "planned" && endpoint.info.State != "active" || l.current != nil && l.current.Info.EndpointID != endpoint.info.EndpointID) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
	}
	if scope == "manual" && len(l.endpoints) != 0 {
		n.mu.Unlock()
		return info, errors.New("NETWORK_ATTEMPT_CLOSURE_PENDING")
	}
	next := n.newBinding(device, sessionID, owner, scope, rules, revision)
	if endpoint != nil {
		next.Info.AttemptID, next.Info.EndpointID = endpoint.info.AttemptID, endpoint.info.EndpointID
	}
	if scope == "manual" && l.session.MockSetID != "" && l.session.MockRevision != "" {
		next.Info.MockSetID = l.session.MockSetID
		next.Info.MockRevision = l.session.MockRevision
	}
	resource := bindingResource(next.Info)
	if e := n.DB.Batch(ctx, []store.Doc{{Kind: "binding", ID: next.Info.BindingID, Workspace: l.session.WorkspaceID, Value: next.Info}, {Kind: "closure", ID: resource.ResourceID, Workspace: l.session.WorkspaceID, Value: resource}}, "network.activation_planned", next.Info.BindingID, nil); e != nil {
		n.mu.Unlock()
		return next.Info, e
	}
	old := append([]*runtimeBinding{}, l.pending...)
	if l.current != nil {
		found := false
		for _, b := range old {
			if b == l.current {
				found = true
			}
		}
		if !found {
			old = append(old, l.current)
		}
	}
	l.pending = old
	l.current = next
	if endpoint != nil {
		endpoint.current = next
	}
	connections := []*boundConn{}
	for c := range l.conns {
		if c.binding != next {
			connections = append(connections, c)
		}
	}
	for _, b := range old {
		b.Info.State = "draining"
	}
	n.mu.Unlock()
	activated := false
	defer func() {
		if !activated {
			next.stop()
			n.mu.Lock()
			// A concurrent close may already have sealed this exact producer.
			// A late activation failure cannot invalidate its closing receipt.
			if next.Info.State != "sealed" {
				next.Info.State = "unresolved"
				next.Info.Ready = false
				_ = n.DB.Put(context.Background(), "binding", next.Info.BindingID, l.session.WorkspaceID, next.Info)
			}
			info = next.Info
			n.mu.Unlock()
		}
	}()
	deadline := time.Now().Add(n.drain)
	for _, c := range connections {
		_ = c.SetWriteDeadline(deadline)
		c.goAway()
		if c.active.Load() == 0 || c.upgraded.Load() {
			_ = c.Close()
		}
	}
	drained, terminated := int64(0), int64(0)
	for _, c := range connections {
		for c.active.Load() > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		if c.active.Load() > 0 {
			terminated++
		}
		_ = c.Close()
		drained++
	}
	for _, b := range old {
		b.stop()
		b.Transport.CloseIdleConnections()
	}
	// Socket close is not handler completion. Retain the old binding until all its producers and evidence buffers finish.
	closureDeadline := time.Now().Add(2 * time.Second)
	for {
		active := int64(0)
		for _, b := range old {
			active += b.Active.Load()
		}
		if active == 0 {
			break
		}
		if time.Now().After(closureDeadline) || ctx.Err() != nil {
			return next.Info, errors.New("ACTIVATION_UNRESOLVED")
		}
		time.Sleep(5 * time.Millisecond)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown || n.listeners[device] != l || !listenerLive(l) || l.current != next || endpoint != nil && endpoint.closing {
		return next.Info, errors.New("ACTIVATION_REPLACED")
	}
	next.Info.Ready = true
	next.Info.State = "active"
	next.Info.Drained = drained
	next.Info.Terminated = terminated
	docs := []store.Doc{}
	for _, b := range old {
		b.Info.State = "sealed"
		b.Info.ClosedAt = store.Now()
		docs = append(docs, store.Doc{Kind: "binding", ID: b.Info.BindingID, Workspace: l.session.WorkspaceID, Value: b.Info})
		closed := bindingResource(b.Info)
		closed.Status = "closed"
		closed.ProofRef = "sealed-binding:" + b.Info.BindingID
		docs = append(docs, store.Doc{Kind: "closure", ID: closed.ResourceID, Workspace: l.session.WorkspaceID, Value: closed})
	}
	if guard != nil {
		extra, e := guard(next.Info)
		if e != nil {
			return next.Info, e
		}
		docs = append(docs, extra...)
	}
	if endpoint != nil {
		var stored contracts.NetworkAttemptEndpoint
		endpointRevision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", endpoint.info.EndpointID, workspace, &stored)
		if err != nil || stored.State == "closed" || stored.State == "unresolved" {
			return next.Info, errors.New("NETWORK_ENDPOINT_CHANGED")
		}
		stored.BindingID, stored.State = next.Info.BindingID, "active"
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &endpointRevision})
		endpoint.info = stored
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: next.Info.BindingID, Workspace: l.session.WorkspaceID, Value: next.Info})
	if e := n.DB.Batch(ctx, docs, "network.activated", next.Info.BindingID, map[string]any{"ready": true, "drained": drained, "terminated": terminated}); e != nil {
		return next.Info, e
	}
	for _, doc := range docs {
		if doc.Kind == "network_session" {
			if session, ok := doc.Value.(Session); ok {
				l.session = session
			}
		}
	}
	l.pending = nil
	close(next.Ready)
	activated = true
	return next.Info, nil
}
func (n *Netplane) Sessions(ctx context.Context, workspace string) ([]Session, error) {
	rows, e := n.DB.List(ctx, "network_session", workspace)
	out := []Session{}
	for _, r := range rows {
		var s Session
		if err := json.Unmarshal(r, &s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, e
}
func (n *Netplane) edit(ctx context.Context, workspace, id, generation string, rules []Rule, mockSetID string, workspaceRevision int64) (Session, error) {
	if e := ValidateRules(ctx, rules); e != nil {
		return Session{}, e
	}
	n.mu.Lock()
	var s Session
	rev, e := n.DB.Get(ctx, "network_session", id, &s)
	if e != nil {
		n.mu.Unlock()
		return s, e
	}
	if s.WorkspaceID != workspace {
		n.mu.Unlock()
		return s, errors.New("FORBIDDEN")
	}
	if s.Generation != generation {
		n.mu.Unlock()
		return s, store.ErrConflict
	}
	if s.State != "active" && s.State != "paused" {
		n.mu.Unlock()
		return s, errors.New("SESSION_NOT_EDITABLE")
	}
	num, e := strconv.ParseUint(generation, 10, 64)
	if e != nil || num == ^uint64(0) {
		n.mu.Unlock()
		return s, errors.New("generation exhausted")
	}
	wasActive := s.State == "active"
	s.Generation = strconv.FormatUint(num+1, 10)
	s.Rules = rules
	s.RulesHash = rulesHash(rules)
	s.MockSetID, s.MockRevision = mockSetID, ""
	if mockSetID != "" {
		s.MockRevision = s.RulesHash
	}
	if wasActive {
		s.State = "paused"
	}
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &workspaceRevision, ReadOnly: true}, {Kind: "network_session", ID: id, Workspace: workspace, Value: s, Expected: &rev}}, "network.rules_edited", id, nil); e != nil {
		n.mu.Unlock()
		return s, e
	}
	if listener := n.listeners[s.DeviceID]; listener != nil && listener.session.SessionID == id {
		listener.session = s
	}
	n.mu.Unlock()
	if wasActive {
		resumed, resumeErr := n.Resume(ctx, workspace, s)
		if resumeErr != nil {
			return s, &editError{Session: s, Cause: resumeErr}
		}
		return resumed, nil
	}
	return s, nil
}

// Apply publishes one immutable MockSet revision and binds it to each target
// session independently. There is deliberately no cross-device transaction:
// every result carries its CAS outcome and a partial application remains
// visible in the MockSet record instead of pretending all devices switched.
func (n *Netplane) apply(ctx context.Context, workspace string, sessionIDs []string, expected map[string]string, rules []Rule, workspaceRevision int64) (map[string]any, error) {
	if len(sessionIDs) == 0 {
		return nil, errors.New("MOCK_TARGETS_REQUIRED")
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, id := range sessionIDs {
		if id == "" || seen[id] {
			return nil, errors.New("MOCK_TARGETS_INVALID")
		}
		seen[id] = true
	}
	mockSetID := store.ID("mockset")
	revision := rulesHash(rules)
	set := map[string]any{"mockSetId": mockSetID, "workspaceId": workspace, "revision": revision, "rulesHash": revision, "rules": rules, "sessionIds": sessionIDs, "state": "pending", "createdAt": store.Now()}
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &workspaceRevision, ReadOnly: true}, {Kind: "mock_set", ID: mockSetID, Workspace: workspace, Value: set, CreateOnly: true}}, "network.mockset_planned", mockSetID, nil); err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(sessionIDs))
	failed := 0
	for _, id := range sessionIDs {
		if err := ctx.Err(); err != nil {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "not_started", "error": "REQUEST_CANCELED"})
			continue
		}
		generation := expected[id]
		if generation == "" {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "failed", "error": "MOCK_GENERATION_REQUIRED"})
			continue
		}
		updated, err := n.edit(ctx, workspace, id, generation, rules, mockSetID, workspaceRevision)
		if err != nil {
			// editError is emitted only after this exact rules + provenance
			// transaction committed. Ordinary CAS/workspace failures admit no
			// mutation, even when another session has an identical rules hash.
			var committed *editError
			if errors.As(err, &committed) && committed.Session.WorkspaceID == workspace && committed.Session.SessionID == id && committed.Session.MockSetID == mockSetID {
				var current Session
				readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_, readErr := n.DB.GetInWorkspace(readCtx, "network_session", id, workspace, &current)
				cancel()
				state := "committed_unconfirmed"
				if readErr == nil && sameSessionControl(current, committed.Session) {
					state = "pending_unbound"
				}
				failed++
				results = append(results, map[string]any{"sessionId": id, "state": state, "generation": committed.Session.Generation, "mockSetId": mockSetID, "revision": revision, "error": err.Error()})
				continue
			}
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "failed", "error": err.Error()})
			continue
		}
		if updated.State != "active" || updated.BindingID == "" {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "pending_unbound", "generation": updated.Generation, "mockSetId": mockSetID, "revision": revision, "error": "session_not_active"})
			continue
		}
		results = append(results, map[string]any{"sessionId": id, "state": "applied", "generation": updated.Generation, "bindingId": updated.BindingID, "mockSetId": mockSetID, "revision": revision})
	}
	state := "applied"
	if failed > 0 {
		state = "partial"
	}
	set["state"] = state
	set["results"] = results
	receipt := map[string]any{"mockSetId": mockSetID, "revision": revision, "rulesHash": revision, "state": state, "results": results}
	// Cancellation stops further target edits, but must not discard edits that
	// already committed. Finish only this receipt using a bounded detached ctx.
	receiptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := n.DB.Put(receiptCtx, "mock_set", mockSetID, workspace, set); err != nil {
		return nil, &ApplyError{Receipt: receipt, Cause: err}
	}
	return receipt, nil
}

// These fields identify the control snapshot whose owner/closure was checked.
// Generation is a rules revision, not an ownership epoch: borrow and restore
// preserve it but change BorrowedBy and BindingID.
func sameSessionControl(a, b Session) bool {
	return a.SessionID == b.SessionID && a.WorkspaceID == b.WorkspaceID && a.DeviceID == b.DeviceID &&
		a.Generation == b.Generation && a.State == b.State && a.BindingID == b.BindingID && a.BorrowedBy == b.BorrowedBy &&
		a.RulesHash == b.RulesHash && a.MockSetID == b.MockSetID && a.MockRevision == b.MockRevision &&
		a.RouteID == b.RouteID && a.Address == b.Address && a.SourceAddress == b.SourceAddress && !a.RulesOmitted && !b.RulesOmitted
}

func (n *Netplane) Borrow(ctx context.Context, workspace, device, run string, confirmed bool) (string, error) {
	if err := n.DB.DispatchError(); err != nil {
		return "", err
	}
	pc, wsRevision, days, e := n.snapshotPolicy(ctx, workspace)
	if e != nil {
		return "", e
	}
	n.mu.Lock()
	l := n.listeners[device]
	if n.shuttingDown {
		n.mu.Unlock()
		return "", errors.New("NETWORK_STOPPING")
	}
	if l == nil {
		n.mu.Unlock()
		return "", nil
	}
	var s Session
	rev, e := n.DB.Get(ctx, "network_session", l.session.SessionID, &s)
	if e != nil {
		n.mu.Unlock()
		return "", e
	}
	if s.WorkspaceID != workspace {
		n.mu.Unlock()
		return "", errors.New("FORBIDDEN")
	}
	if !listenerLive(l) || s.State != "active" || !confirmed {
		n.mu.Unlock()
		return "", errors.New("MANUAL_NETWORK_BUSY")
	}
	if s.RouteID != "" {
		var route contracts.ProxyRoute
		if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", s.RouteID, workspace, &route); err != nil || route.State != "ready" || route.SessionID != s.SessionID || route.ProofRef == "" {
			n.mu.Unlock()
			return "", errors.New("PROXY_ROUTE_NOT_READY")
		}
	}
	if l.current == nil || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != s.SessionID || l.current.Info.BindingID != s.BindingID {
		n.mu.Unlock()
		return "", errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	snapshot, e := n.snapshotFor(ctx, s, "borrow", "sealing", run, pc, days)
	if e != nil {
		n.mu.Unlock()
		return "", e
	}
	snapshot.InFlight = l.current.Active.Load()
	s.State = "paused"
	s.BorrowedBy = run
	restore := contracts.ResourceClosure{ResourceID: run + ":restore:" + s.SessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: run, DeviceID: device, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"snapshotId": snapshot.SnapshotID}}
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true}, {Kind: "network_session", ID: s.SessionID, Workspace: workspace, Value: s, Expected: &rev}, {Kind: "closure", ID: restore.ResourceID, Workspace: workspace, Value: restore}, {Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: workspace, Value: snapshot, CreateOnly: true}}, "network.borrowed", s.SessionID, map[string]any{"snapshotId": snapshot.SnapshotID}); e != nil {
		n.mu.Unlock()
		return "", e
	}
	l.session = s
	n.mu.Unlock()
	_, closeErr := n.closeSelectedBindings(ctx, l, s.SessionID, func(b *runtimeBinding) bool {
		return b != nil && b.Info.OwnerScope == "manual" && b.Info.OwnerID == s.SessionID && b.Info.BindingID == snapshot.BindingID
	})
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	finishErr := n.finishBorrowSnapshot(persist, snapshot, closeErr)
	return s.SessionID, errors.Join(closeErr, finishErr)
}

// Resume consumes the captured session whose borrower closure was checked by
// Orchestrator. It never substitutes a later owner with the same rules revision.
func (n *Netplane) Resume(ctx context.Context, workspace string, expected Session) (Session, error) {
	if err := n.DB.DispatchError(); err != nil {
		return Session{}, err
	}
	if expected.WorkspaceID != workspace {
		return Session{}, errors.New("FORBIDDEN")
	}
	n.mu.Lock()
	var s Session
	rev, e := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, workspace, &s)
	hasListener := n.listeners[s.DeviceID] != nil
	listenerMatches := !hasListener || n.listeners[s.DeviceID].session.SessionID == s.SessionID
	n.mu.Unlock()
	if e != nil {
		return Session{}, e
	}
	if !sameSessionControl(s, expected) {
		return Session{}, store.ErrConflict
	}
	if s.State != "paused" {
		return s, errors.New("SESSION_NOT_PAUSED")
	}
	if !listenerMatches {
		return s, errors.New("NETWORK_BUSY")
	}
	if !hasListener {
		s.BorrowedBy = ""
		return n.open(ctx, s, &rev)
	}
	var final Session
	_, e = n.activate(ctx, workspace, s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, s.Rules, &expected, func(binding contracts.Binding) ([]store.Doc, error) {
		var latest Session
		rev, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &latest)
		if err != nil {
			return nil, err
		}
		if !sameSessionControl(latest, expected) {
			return nil, store.ErrConflict
		}
		latest.State, latest.BorrowedBy = "active", ""
		latest.BindingID = binding.BindingID
		latest.MockSetID, latest.MockRevision = binding.MockSetID, binding.MockRevision
		latest.RulesHash = binding.ScopeHash
		final = latest
		return []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Value: latest, Expected: &rev}}, nil
	}, nil)
	if e != nil {
		return s, e
	}
	// activate publishes the final session while holding n.mu; no later owner
	// may be overwritten here after its critical section has ended.
	return final, nil
}

func (n *Netplane) BindingFlows(ctx context.Context, workspace, binding string) ([]contracts.Flow, error) {
	pc, err := n.Evidence.PrivacyContext(ctx, workspace)
	if err != nil {
		return nil, err
	}
	flows, err := n.storedFlows(ctx, workspace, binding)
	if err != nil {
		return nil, err
	}
	return redactSnapshotFlows(pc, flows)
}

func (n *Netplane) RuleExists(ctx context.Context, workspace, bindingID, ruleID string) (bool, error) {
	if bindingID == "" || ruleID == "" {
		return false, errors.New("MOCK_RULE_REQUIRED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, listener := range n.listeners {
		if listener.session.WorkspaceID != workspace {
			continue
		}
		bindings := append([]*runtimeBinding{}, listener.pending...)
		if listener.current != nil {
			bindings = append(bindings, listener.current)
		}
		for _, binding := range bindings {
			if binding.Info.BindingID != bindingID {
				continue
			}
			for _, rule := range binding.Rules {
				if rule.ID == ruleID {
					return true, nil
				}
			}
			return false, nil
		}
	}
	return false, nil
}
func (n *Netplane) storedFlows(ctx context.Context, workspace, binding string) ([]contracts.Flow, error) {
	if binding == "" {
		return nil, errors.New("NETWORK_BINDING_REQUIRED")
	}
	out := []contracts.Flow{}
	var after, high int64
	for {
		rows, boundary, more, err := n.DB.NetworkRows(ctx, "flow", workspace, "binding", binding, after, high, 100, false, nil)
		if err != nil {
			return nil, err
		}
		high = boundary
		for _, row := range rows {
			var flow contracts.Flow
			if err := contracts.DecodeJSON(row.Body, &flow); err != nil {
				return nil, err
			}
			if flow.BindingID != binding {
				return nil, errors.New("NETWORK_FLOW_BINDING_INVALID")
			}
			out = append(out, flow)
			after = row.Sequence
		}
		if !more {
			return out, nil
		}
	}
}
func (n *Netplane) CloseSession(ctx context.Context, workspace, id string) error {
	return n.closeSession(ctx, workspace, id, false)
}
func (n *Netplane) Close() error {
	n.mu.Lock()
	n.shuttingDown = true
	sessions := []Session{}
	for _, l := range n.listeners {
		sessions = append(sessions, l.session)
	}
	n.mu.Unlock()
	var result error
	for _, session := range sessions {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result = errors.Join(result, n.closeSession(ctx, session.WorkspaceID, session.SessionID, true))
		cancel()
	}
	return result
}
