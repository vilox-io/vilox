package netplane

import (
	"context"
	"crypto/subtle"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type Rule struct {
	BodyBase64     string            `json:"bodyBase64,omitempty"`
	Direction      string            `json:"direction,omitempty"`
	ID             string            `json:"id"`
	Method         string            `json:"method,omitempty"`
	Host           string            `json:"host,omitempty"`
	Path           string            `json:"path,omitempty"`
	Action         string            `json:"action"`
	Status         int               `json:"status,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	RequestHeaders map[string]string `json:"requestHeaders,omitempty"`
	Query          map[string]string `json:"query,omitempty"`
	Body           string            `json:"body,omitempty"`
	DelayMs        int               `json:"delayMs,omitempty"`
	OnError        string            `json:"onError,omitempty"`
	MessageType    string            `json:"messageType,omitempty"`
	Patches        []Patch           `json:"patches,omitempty"`
	SchemaSources  map[string]string `json:"schemaSources,omitempty"`
	SchemaRoots    []string          `json:"schemaRoots,omitempty"`
	GRPC           bool              `json:"grpc,omitempty"`
}
type Session struct {
	SessionID     string `json:"sessionId"`
	WorkspaceID   string `json:"workspaceId"`
	DeviceID      string `json:"deviceId"`
	Generation    string `json:"generation"`
	State         string `json:"state"`
	Address       string `json:"address"`
	SourceAddress string `json:"sourceAddress"`
	Rules         []Rule `json:"rules"`
	ProxyAuth     bool   `json:"proxyAuth"`
	BorrowedBy    string `json:"borrowedBy,omitempty"`
	BindingID     string `json:"bindingId,omitempty"`
	MockSetID     string `json:"mockSetId,omitempty"`
	MockRevision  string `json:"mockRevision,omitempty"`
	RulesHash     string `json:"rulesHash,omitempty"`
}

type EditError struct {
	Session Session
	Cause   error
}

func (e *EditError) Error() string { return e.Cause.Error() }
func (e *EditError) Unwrap() error { return e.Cause }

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
	pending []*runtimeBinding
	session Session
	server  *http.Server
	net     net.Listener
	current *runtimeBinding
	conns   map[*boundConn]bool
	CA      *CA
	auth    string
}
type Netplane struct {
	DB        *store.Store
	Evidence  *evidence.Store
	Privacy   *privacy.Privacy
	mu        sync.Mutex
	listeners map[string]*listener
	drain     time.Duration
}

func New(s *store.Store, e *evidence.Store, p *privacy.Privacy) *Netplane {
	return &Netplane{DB: s, Evidence: e, Privacy: p, listeners: map[string]*listener{}, drain: 5 * time.Second}
}
func ValidateRules(ctx context.Context, rules []Rule) error {
	ids := map[string]bool{}
	for _, r := range rules {
		if r.ID == "" || ids[r.ID] {
			return errors.New("rule IDs must be unique and nonempty")
		}
		ids[r.ID] = true
		if r.DelayMs < 0 || r.DelayMs > 60000 {
			return errors.New("rule delay outside budget")
		}
		switch r.Action {
		case "mock", "pass", "error", "patch":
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
	if e != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsUnspecified() {
		return s, errors.New("select a specific listen interface/address")
	}
	if net.ParseIP(s.SourceAddress) == nil {
		return s, errors.New("source IP required; source filtering is route evidence only")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.listeners[s.DeviceID]; ok {
		return s, errors.New("NETWORK_BUSY")
	}
	ca, e := LoadCA(n.Privacy.Keys, s.WorkspaceID)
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
	auth := ""
	if s.ProxyAuth {
		key, e := n.Privacy.Keys.Get("proxy/" + s.SessionID)
		if errors.Is(e, privacy.ErrKeyNotFound) {
			key = []byte(store.ID("proxycred"))
			e = n.Privacy.Keys.Set("proxy/"+s.SessionID, key)
		}
		if e != nil {
			ln.Close()
			return s, e
		}
		auth = string(key)
	}
	l := &listener{session: s, net: ln, conns: map[*boundConn]bool{}, CA: ca, auth: auth}
	b := n.newBinding(s.DeviceID, s.SessionID, "manual", s.Rules, s.Generation)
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
	resource := lifecycle.BindingResource(b.Info)
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: expected}, {Kind: "binding", ID: b.Info.BindingID, Workspace: s.WorkspaceID, Value: b.Info}, {Kind: "closure", ID: resource.ResourceID, Workspace: s.WorkspaceID, Value: resource}}, "network.opened", s.SessionID, nil); e != nil {
		ln.Close()
		return s, e
	}
	n.listeners[s.DeviceID] = l
	go l.server.Serve(&boundListener{Listener: ln, n: n, l: l})
	return s, nil
}
func (n *Netplane) newBinding(device, owner, scope string, rules []Rule, revision string) *runtimeBinding {
	raw, _ := json.Marshal(rules)
	ctx, cancel := context.WithCancel(context.Background())
	ruleRevision := rulesHash(rules)
	mockSet := "mockset:" + privacy.Hash([]byte(scope + ":" + ruleRevision))[:16]
	return &runtimeBinding{Info: contracts.Binding{BindingID: store.ID("binding"), DeviceID: device, OwnerID: owner, OwnerScope: scope, ScopeHash: privacy.Hash(raw), Revision: revision, MockSetID: mockSet, MockRevision: ruleRevision, State: "prepared", AcceptedAt: store.Now()}, Rules: append([]Rule{}, rules...), Ready: make(chan struct{}), Transport: &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, MaxConnsPerHost: 8, MaxIdleConns: 32, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, ctx: ctx, cancel: cancel}
}
func (n *Netplane) Activate(ctx context.Context, device, owner, scope, revision string, rules []Rule) (contracts.Binding, error) {
	return n.activate(ctx, device, owner, scope, revision, rules, nil)
}
func (n *Netplane) activate(ctx context.Context, device, owner, scope, revision string, rules []Rule, guard func(contracts.Binding) ([]store.Doc, error)) (info contracts.Binding, err error) {
	if err = n.DB.DispatchError(); err != nil {
		return info, err
	}
	if e := ValidateRules(ctx, rules); e != nil {
		return info, e
	}
	n.mu.Lock()
	l := n.listeners[device]
	if l == nil {
		n.mu.Unlock()
		return info, errors.New("NETWORK_NOT_CONFIGURED")
	}
	if scope == "manual" && l.session.SessionID != owner {
		n.mu.Unlock()
		return info, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if l.current != nil && l.current.Info.State == "prepared" {
		n.mu.Unlock()
		return info, errors.New("ACTIVATION_BUSY")
	}
	next := n.newBinding(device, owner, scope, rules, revision)
	if l.session.MockSetID != "" && l.session.MockRevision != "" {
		next.Info.MockSetID = l.session.MockSetID
		next.Info.MockRevision = l.session.MockRevision
	}
	resource := lifecycle.BindingResource(next.Info)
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
			next.Info.State = "unresolved"
			next.Info.Ready = false
			_ = n.DB.Put(context.Background(), "binding", next.Info.BindingID, l.session.WorkspaceID, next.Info)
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
	if l.current != next {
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
		closed := lifecycle.BindingResource(b.Info)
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
	docs = append(docs, store.Doc{Kind: "binding", ID: next.Info.BindingID, Workspace: l.session.WorkspaceID, Value: next.Info})
	if e := n.DB.Batch(ctx, docs, "network.activated", next.Info.BindingID, map[string]any{"ready": true, "drained": drained, "terminated": terminated}); e != nil {
		return next.Info, e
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
func (n *Netplane) Edit(ctx context.Context, workspace, id, generation string, rules []Rule) (Session, error) {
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
	num, e := strconv.ParseUint(generation, 10, 64)
	if e != nil || num == ^uint64(0) {
		n.mu.Unlock()
		return s, errors.New("generation exhausted")
	}
	wasActive := s.State == "active"
	s.Generation = strconv.FormatUint(num+1, 10)
	s.Rules = rules
	s.RulesHash = rulesHash(rules)
	s.MockSetID = ""
	s.MockRevision = ""
	if wasActive {
		s.State = "paused"
	}
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: id, Workspace: workspace, Value: s, Expected: &rev}}, "network.rules_edited", id, nil); e != nil {
		n.mu.Unlock()
		return s, e
	}
	if listener := n.listeners[s.DeviceID]; listener != nil && listener.session.SessionID == id {
		listener.session = s
	}
	n.mu.Unlock()
	if wasActive {
		resumed, resumeErr := n.Resume(ctx, workspace, id, s.Generation, true)
		if resumeErr != nil {
			var current Session
			if _, readErr := n.DB.Get(ctx, "network_session", id, &current); readErr == nil {
				return current, &EditError{Session: current, Cause: resumeErr}
			}
			return s, &EditError{Session: s, Cause: resumeErr}
		}
		return resumed, nil
	}
	return s, nil
}

// Apply publishes one immutable MockSet revision and binds it to each target
// session independently. There is deliberately no cross-device transaction:
// every result carries its CAS outcome and a partial application remains
// visible in the MockSet record instead of pretending all devices switched.
func (n *Netplane) Apply(ctx context.Context, workspace string, sessionIDs []string, expected map[string]string, rules []Rule) (map[string]any, error) {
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
	if err := n.DB.Put(ctx, "mock_set", mockSetID, workspace, set); err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(sessionIDs))
	failed := 0
	for _, id := range sessionIDs {
		generation := expected[id]
		if generation == "" {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "failed", "error": "MOCK_GENERATION_REQUIRED"})
			continue
		}
		updated, err := n.Edit(ctx, workspace, id, generation, rules)
		if err != nil {
			if updated.Generation != "" && updated.RulesHash == revision {
				updated.MockSetID = mockSetID
				updated.MockRevision = revision
				metaErr := n.persistMockMetadata(ctx, updated)
				if metaErr == nil {
					failed++
					results = append(results, map[string]any{"sessionId": id, "state": "pending_unbound", "generation": updated.Generation, "bindingId": updated.BindingID, "mockSetId": mockSetID, "revision": revision, "error": err.Error()})
					continue
				}
				err = errors.Join(err, metaErr)
			}
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "failed", "error": err.Error()})
			continue
		}
		updated.MockSetID = mockSetID
		updated.MockRevision = revision
		updated.RulesHash = revision
		if updated.State != "active" || updated.BindingID == "" {
			failed++
			if metaErr := n.persistMockMetadata(ctx, updated); metaErr != nil {
				results = append(results, map[string]any{"sessionId": id, "state": "pending_unbound", "generation": updated.Generation, "error": metaErr.Error()})
			} else {
				results = append(results, map[string]any{"sessionId": id, "state": "pending_unbound", "generation": updated.Generation, "mockSetId": mockSetID, "revision": revision, "error": "session_not_active"})
			}
			continue
		}
		if err = n.persistMockMetadata(ctx, updated); err != nil {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "applied_unbound", "generation": updated.Generation, "bindingId": updated.BindingID, "rulesHash": revision, "error": err.Error()})
			continue
		}
		if err = n.persistBindingMock(ctx, updated); err != nil {
			failed++
			results = append(results, map[string]any{"sessionId": id, "state": "applied_unbound", "generation": updated.Generation, "bindingId": updated.BindingID, "mockSetId": mockSetID, "revision": revision, "error": err.Error()})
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
	if err := n.DB.Put(ctx, "mock_set", mockSetID, workspace, set); err != nil {
		return nil, err
	}
	return map[string]any{"mockSetId": mockSetID, "revision": revision, "rulesHash": revision, "state": state, "results": results}, nil
}

func (n *Netplane) persistMockMetadata(ctx context.Context, session Session) error {
	var current Session
	revision, err := n.DB.Get(ctx, "network_session", session.SessionID, &current)
	if err != nil {
		return err
	}
	if current.WorkspaceID != session.WorkspaceID || current.Generation != session.Generation {
		return store.ErrConflict
	}
	current.MockSetID = session.MockSetID
	current.MockRevision = session.MockRevision
	current.RulesHash = session.RulesHash
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Value: current, Expected: &revision}}, "network.mockset_bound", session.SessionID, map[string]any{"mockSetId": session.MockSetID, "revision": session.MockRevision}); err != nil {
		return err
	}
	n.mu.Lock()
	if listener := n.listeners[session.DeviceID]; listener != nil && listener.session.SessionID == session.SessionID {
		listener.session.MockSetID = session.MockSetID
		listener.session.MockRevision = session.MockRevision
		listener.session.RulesHash = session.RulesHash
	}
	n.mu.Unlock()
	return nil
}

func (n *Netplane) persistBindingMock(ctx context.Context, session Session) error {
	if session.BindingID == "" {
		return nil
	}
	var binding contracts.Binding
	revision, err := n.DB.Get(ctx, "binding", session.BindingID, &binding)
	if err != nil {
		return err
	}
	binding.MockSetID = session.MockSetID
	binding.MockRevision = session.MockRevision
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "binding", ID: session.BindingID, Workspace: session.WorkspaceID, Value: binding, Expected: &revision}}, "network.mockset_bound", session.BindingID, map[string]any{"mockSetId": session.MockSetID, "revision": session.MockRevision}); err != nil {
		return err
	}
	n.mu.Lock()
	if listener := n.listeners[session.DeviceID]; listener != nil && listener.current != nil && listener.current.Info.BindingID == session.BindingID {
		listener.current.Info.MockSetID = session.MockSetID
		listener.current.Info.MockRevision = session.MockRevision
	}
	n.mu.Unlock()
	return nil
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
	if s.State != "active" || !confirmed {
		n.mu.Unlock()
		return "", errors.New("MANUAL_NETWORK_BUSY")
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
	n.mu.Unlock()
	_, closeErr := n.closeSelectedBindings(ctx, l, s.SessionID, func(b *runtimeBinding) bool {
		return b != nil && b.Info.OwnerScope == "manual" && b.Info.OwnerID == s.SessionID && b.Info.BindingID == snapshot.BindingID
	})
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	finishErr := n.finishBorrowSnapshot(persist, snapshot, closeErr)
	return s.SessionID, errors.Join(closeErr, finishErr)
}
func (n *Netplane) Resume(ctx context.Context, workspace, id, generation string, criticalClosed bool) (Session, error) {
	if err := n.DB.DispatchError(); err != nil {
		return Session{}, err
	}
	if !criticalClosed {
		return Session{}, errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	n.mu.Lock()
	var s Session
	rev, e := n.DB.Get(ctx, "network_session", id, &s)
	hasListener := n.listeners[s.DeviceID] != nil
	listenerMatches := !hasListener || n.listeners[s.DeviceID].session.SessionID == id
	n.mu.Unlock()
	if e != nil {
		return s, e
	}
	if s.WorkspaceID != workspace {
		return s, errors.New("FORBIDDEN")
	}
	if s.Generation != generation {
		return s, store.ErrConflict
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
	_, e = n.activate(ctx, s.DeviceID, id, "manual", generation, s.Rules, func(binding contracts.Binding) ([]store.Doc, error) {
		var latest Session
		rev, e := n.DB.Get(ctx, "network_session", id, &latest)
		if e != nil {
			return nil, e
		}
		if latest.Generation != generation || latest.State != "paused" {
			return nil, store.ErrConflict
		}
		latest.State = "active"
		latest.BorrowedBy = ""
		latest.BindingID = binding.BindingID
		latest.MockSetID = binding.MockSetID
		latest.MockRevision = binding.MockRevision
		latest.RulesHash = binding.ScopeHash
		final = latest
		return []store.Doc{{Kind: "network_session", ID: id, Workspace: workspace, Value: latest, Expected: &rev}}, nil
	})
	if e != nil {
		return s, e
	}
	n.mu.Lock()
	if listener := n.listeners[final.DeviceID]; listener != nil && listener.session.SessionID == final.SessionID {
		listener.session = final
	}
	n.mu.Unlock()
	return final, nil
}

func (n *Netplane) Flows(ctx context.Context, workspace, binding string) ([]contracts.Flow, error) {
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
	rows, e := n.DB.List(ctx, "flow", workspace)
	out := []contracts.Flow{}
	for _, r := range rows {
		var f contracts.Flow
		if err := json.Unmarshal(r, &f); err != nil {
			return nil, err
		}
		if binding == "" || f.BindingID == binding {
			out = append(out, f)
		}
	}
	return out, e
}
func (n *Netplane) CloseSession(ctx context.Context, workspace, id string) error {
	n.mu.Lock()
	var s Session
	_, e := n.DB.Get(ctx, "network_session", id, &s)
	if e != nil {
		n.mu.Unlock()
		return e
	}
	if s.WorkspaceID != workspace {
		n.mu.Unlock()
		return errors.New("FORBIDDEN")
	}
	if s.State == "paused" && s.BorrowedBy != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	l := n.listeners[s.DeviceID]
	if l != nil && l.session.SessionID != id {
		l = nil
	}
	if l != nil {
		delete(n.listeners, s.DeviceID)
	}
	n.mu.Unlock()
	var closeErr error
	if l != nil {
		l.net.Close()
		l.server.Close()
		_, closeErr = n.closeBindings(ctx, l, "")
	}
	s.State = "ended"
	if closeErr != nil {
		s.State = "unresolved"
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(closeErr, n.DB.Put(persist, "network_session", id, workspace, s))
}
func (n *Netplane) Close() error {
	n.mu.Lock()
	listeners := []*listener{}
	for _, l := range n.listeners {
		listeners = append(listeners, l)
	}
	n.listeners = map[string]*listener{}
	n.mu.Unlock()
	var result error
	for _, l := range listeners {
		l.net.Close()
		l.server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := n.closeBindings(ctx, l, "")
		cancel()
		result = errors.Join(result, err)
	}
	return result
}

func (n *Netplane) ProxyCredential(ctx context.Context, workspace, id string) (string, error) {
	var s Session
	_, e := n.DB.Get(ctx, "network_session", id, &s)
	if e != nil || s.WorkspaceID != workspace {
		return "", errors.New("FORBIDDEN")
	}
	b, e := n.Privacy.Keys.Get("proxy/" + id)
	return string(b), e
}
func authEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
