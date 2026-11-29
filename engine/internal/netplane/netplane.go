package netplane

import (
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"log/slog"
	"net"
	"net/http"
	"net/textproto"
	"slices"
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
	admission       sync.Mutex
	admissionClosed bool
	rulesRetired    bool // request head replaced; existing leases remain live
	cleanupMu       sync.Mutex
	cleanupErr      error
	Active          bindingActivity
	Info            contracts.Binding
	Rules           []Rule
	plan            *rulePlan
	baseRulesHash   string
	environment     *networkEnvironment
	dynamic         *attemptRuleRuntime
	recordings      map[string]bool
	stateNamespace  string
	ruleIDs         map[string]bool
	Ready           chan struct{}
	Transport       *http.Transport
	hostProxy       atomic.Pointer[hostProxyUpstream]
	ctx             context.Context
	cancel          context.CancelFunc
}

func (b *runtimeBinding) enter() bool {
	b.admission.Lock()
	defer b.admission.Unlock()
	if b.admissionClosed || b.ctx.Err() != nil {
		return false
	}
	b.Active.Add(1)
	return true
}

// Fencing future requests does not cancel admitted work or release its rules.
// Capture retirement can remain unresolved while these exact producers drain.
func (b *runtimeBinding) fenceAdmission() {
	b.admission.Lock()
	b.admissionClosed = true
	b.admission.Unlock()
}

func (b *runtimeBinding) stop() {
	b.admission.Lock()
	b.admissionClosed = true
	b.cancel()
	b.stopAttemptRules()
	b.Active.retire()
	b.admission.Unlock()
}

type listener struct {
	workspaceID      string
	deviceID         string
	sourceAddress    string
	pending          []*runtimeBinding
	session          Session
	server           *http.Server
	net              net.Listener
	current          *runtimeBinding
	conns            map[*boundConn]bool
	CA               *CA
	serveDone        chan struct{}
	closing          bool
	retiring         bool
	closeResult      *sessionClose
	captureRestoring bool
	iosLifetimeID    string
	endpoints        map[string]*attemptEndpoint
	materials        *captureMaterialPage
	hostProxy        *hostProxyUpstream
}
type Netplane struct {
	DB                           *store.Store
	Evidence                     *evidence.Store
	Routes                       *proxyroute.Manager
	HostRoutes                   *devicehostroute.Manager
	IOSPreparation               *IOSPreparationService
	AndroidCapture               *AndroidCaptureService
	HarmonyCapture               *HarmonyCaptureService
	IOSPacketCapture             *IOSPacketCaptureService
	ConfirmCaptureControl        func(context.Context, contracts.Device) (contracts.Device, error)
	ConfirmPendingCaptureHandoff func(context.Context, string, string, string) error
	ReadCaptureTrust             func(context.Context, contracts.Device, contracts.NativeCaptureTrustRequest) (bool, error)
	CaptureControlFailure        func(context.Context, contracts.Device, error) error
	CloseCaptureSource           func(context.Context, string, string, providers.SourceRetirementAuthorization) (contracts.PreparationRecord, error)
	FenceCaptureSource           func(context.Context, string, string, string, string, contracts.Hold) (contracts.Device, error)
	RunCaptureSourceRetirement   func(context.Context, authz.Principal, string, string, string, contracts.NetworkCaptureSourceTerminationRequest) error
	// Serializes source intents across route calls, which must run outside mu.
	hostRouteMu             sync.Mutex
	mu                      sync.Mutex
	listeners               map[string]*listener
	hostCaptureBridges      map[string]*hostCaptureBridge
	hostCaptureRegistryMu   sync.Mutex
	hostCaptureRegistryGate hostCaptureRegistryGate
	hostCaptureLocksMu      sync.Mutex
	hostCaptureLocks        map[string]*sync.Mutex
	carriers                map[string]*captureCarrierRuntime
	drain                   time.Duration
	captureMemory           *captureMemory
	ruleMemory              *captureMemory
	shuttingDown            bool
	cursorKey               [32]byte
	// Memory-only count of closures running in this process, keyed by
	// Session. Guarded by mu. Zero after an Engine restart by construction.
	closuresInFlight map[string]int
	// Serializes one source lifecycle mutation and closure per Session without
	// holding a non-reentrant mutex across device I/O. Guarded by mu.
	sessionLifecycle map[string]*sessionLifecycleState

	captureObservers         map[*androidCaptureObservation]struct{}
	captureObserversDraining bool
}

func New(s *store.Store, e *evidence.Store) *Netplane {
	n := &Netplane{DB: s, Evidence: e, listeners: map[string]*listener{}, drain: 5 * time.Second,
		carriers:         map[string]*captureCarrierRuntime{},
		sessionLifecycle: map[string]*sessionLifecycleState{},
		captureMemory:    newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes),
		ruleMemory:       newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes)}
	if _, err := rand.Read(n.cursorKey[:]); err != nil {
		panic(err)
	}
	return n
}

func ValidateRules(ctx context.Context, rules []Rule) error {
	plan, err := compileRulePlan(ctx, validationRuleMemory, "validation", rules)
	if err == nil {
		plan.close()
	}
	return err
}
func validateRuleShapes(rules []Rule) error {
	ids := map[string]bool{}
	for _, r := range rules {
		if err := contracts.Validate("NetworkRule", r); err != nil {
			return errors.New("INVALID_NETWORK_RULE")
		}
		if r.ID == "" || ids[r.ID] {
			return errors.New("rule IDs must be unique and nonempty")
		}
		ids[r.ID] = true
		if r.State != nil {
			for _, step := range r.State.Sequence {
				if err := validateRuleShapes([]Rule{responseRule(r, step.Response)}); err != nil {
					return err
				}
			}
		}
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
		case "mock", "pass", "error", "disconnect", "patch", "jsonPatch", "requestHeaders":
		default:
			return errors.New("unsupported rule action")
		}
		if r.Action == "mock" && r.State == nil && (r.Status < 200 || r.Status > 599) {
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
		if r.Action == "patch" {
			if r.MessageType == "" || len(r.Patches) == 0 {
				return errors.New("typed patch requires message type and operations")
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
	return digest.Hash(raw)
}
func (n *Netplane) open(ctx context.Context, s Session, expected *int64) (Session, error) {
	if s.Owner.Kind == "" {
		return s, errors.New("NETWORK_SESSION_OWNER_REQUIRED")
	}
	if s.Rules == nil {
		s.Rules = []Rule{}
	}
	plan, err := compileRulePlan(ctx, n.ruleMemory, s.WorkspaceID, s.Rules)
	if err != nil {
		return s, err
	}
	owned := false
	defer func() {
		if !owned {
			plan.close()
		}
	}()
	host, _, e := net.SplitHostPort(s.Address)
	if e != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsMulticast() {
		return s, errors.New("select an explicit listen IP/address")
	}
	if net.ParseIP(s.SourceAddress) == nil {
		return s, errors.New("source IP required; source filtering is route evidence only")
	}
	if s.SessionID == "" {
		s.SessionID = store.ID("net")
	}
	if s.RuleRevision == "" {
		saved, err := n.materializeRules(ctx, s.WorkspaceID, "manual:"+s.SessionID, s.Rules)
		if err != nil {
			return s, err
		}
		s.RuleRevision = saved.Revision
	} else if err := n.checkRuleRevision(ctx, s.WorkspaceID, s.RuleRevision, s.Rules); err != nil {
		return s, err
	}
	if s.Generation == "" {
		s.Generation = "1"
	}
	// State admission may perform one durable initialization per stateful rule.
	// Keep it outside the registry lock; publication below still checks this
	// exact session and uses the caller's original persisted-session CAS.
	b := n.newBinding(s.DeviceID, s.SessionID, s.SessionID, "manual", plan, s.Generation, &networkEnvironment{})
	defer func() {
		if !owned {
			b.cancel()
		}
	}()
	b.Info.RuleRevision = s.RuleRevision
	b.Info.MockStates, e = n.prepareMockStates(ctx, s.WorkspaceID, b, s.MockStates)
	if e != nil {
		return s, e
	}
	s.MockStates = b.Info.MockStates
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown {
		return s, errors.New("NETWORK_STOPPING")
	}
	if s.SessionID == "" {
		s.SessionID = store.ID("net")
	}
	if _, ok := n.listeners[s.SessionID]; ok {
		return s, errors.New("NETWORK_BUSY")
	}
	if err := n.iosPreparationAdmissionLocked(ctx, s.WorkspaceID, s.SessionID); err != nil {
		return s, err
	}
	ca, e := EnsureHostCA(n.DB)
	if e != nil {
		return s, e
	}
	ln, e := listenHost(ctx, s.Address, nil)
	if e != nil {
		return s, fmt.Errorf("configured endpoint unavailable; no alternate endpoint selected: %w", e)
	}
	s.Address = ln.Addr().String()
	if s.Generation == "" {
		s.Generation = "1"
	}
	s.State = "active"
	s.RulesHash = rulesHash(s.Rules)
	l := &listener{workspaceID: s.WorkspaceID, deviceID: s.DeviceID, sourceAddress: s.SourceAddress, session: s, net: ln, conns: map[*boundConn]bool{}, CA: ca, serveDone: make(chan struct{}), endpoints: map[string]*attemptEndpoint{}}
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
	l.server = n.sessionServer(l)
	resource := bindingResource(b.Info)
	if e = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: expected}, {Kind: "binding", ID: b.Info.BindingID, Workspace: s.WorkspaceID, Value: b.Info}, {Kind: "closure", ID: resource.ResourceID, Workspace: s.WorkspaceID, Value: resource}}, "network.opened", s.SessionID, nil); e != nil {
		ln.Close()
		return s, e
	}
	n.listeners[s.SessionID] = l
	owned = true
	go func() {
		defer close(l.serveDone)
		_ = l.server.Serve(&boundListener{Listener: ln, n: n, l: l})
	}()
	return s, nil
}

// sessionServer is the one HTTP server shape of a Session-level listener. It
// is shared by open and by a rebind that moves the listener to a new address.
func (n *Netplane) sessionServer(l *listener) *http.Server {
	return &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.handle(l, w, r) }), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, boundKey{}, c.(*boundConn))
	}, ConnState: func(c net.Conn, state http.ConnState) { c.(*boundConn).connectionState(state) }}
}
func (n *Netplane) newBinding(device, session, owner, scope string, plan *rulePlan, revision string, environment *networkEnvironment) *runtimeBinding {
	rules := plan.rules
	ctx, cancel := context.WithCancel(context.Background())
	ruleRevision := rulesHash(rules)
	mockSet := "mockset:" + digest.Hash([]byte(scope + ":" + ruleRevision))[:16]
	b := &runtimeBinding{Info: contracts.Binding{BindingID: store.ID("binding"), SessionID: session, DeviceID: device, OwnerID: owner, OwnerScope: scope, ScopeHash: contracts.NetworkBindingScopeHash(ruleRevision, &environment.value), Environment: cloneNetworkEnvironment(&environment.value), Revision: revision, MockSetID: mockSet, MockRevision: ruleRevision, State: "prepared", AcceptedAt: store.Now()}, Rules: rules, plan: plan, baseRulesHash: ruleRevision, environment: environment, ruleIDs: map[string]bool{}, Ready: make(chan struct{}), Transport: &http.Transport{Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true, DialContext: n.upstreamDial(environment, &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}), MaxConnsPerHost: 8, MaxIdleConns: 32, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second, TLSClientConfig: n.upstreamTLSClientConfig()}, ctx: ctx, cancel: cancel}
	if l := n.listeners[session]; l != nil {
		b.hostProxy.Store(l.hostProxy)
	}
	b.Transport.Proxy = b.proxyForRequest
	for _, rule := range rules {
		b.ruleIDs[rule.ID] = true
	}
	b.Active.done = make(chan struct{})
	b.Active.release = func() { b.Rules = nil; plan.close() }
	return b
}

// ActivateRun consumes the exact session granted at admission. A listener that
// appears later is never a grant, even when it happens to use the same device.
func (n *Netplane) ActivateRun(ctx context.Context, workspace, device, owner, sessionID, attemptID string, client contracts.NetworkEndpointClient, networkScope string, rules []Rule, environment contracts.NetworkEnvironment) (contracts.Binding, error) {
	if workspace == "" || owner == "" || sessionID == "" || attemptID == "" || client.DefinitionHash == "" || client.ClientGeneration == "" {
		return contracts.Binding{}, errors.New("NETWORK_NOT_ADMITTED")
	}
	var sourceSession Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &sourceSession); err != nil {
		return contracts.Binding{}, err
	}
	if isHostRouteCapture(sourceSession) {
		return n.activateHostRouteRun(ctx, workspace, device, owner, sessionID, attemptID, client, networkScope, rules, environment)
	}
	environmentPlan, err := compileNetworkEnvironment(environment)
	if err != nil {
		return contracts.Binding{}, err
	}
	if err := n.DB.DispatchError(); err != nil {
		return contracts.Binding{}, err
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return contracts.Binding{}, err
	}
	for _, rule := range rules {
		if rule.State != nil && networkScope == "" {
			return contracts.Binding{}, errors.New("NETWORK_STATE_SCOPE_REQUIRED")
		}
	}
	origin, _ := json.Marshal([]string{"definition", client.DefinitionHash, "scope", networkScope})
	saved, err := n.materializeRules(ctx, workspace, string(origin), rules)
	if err != nil {
		return contracts.Binding{}, err
	}
	if isExplicitProxyCapture(sourceSession) {
		if sourceSession.DeviceID != device || !explicitProxyRunGranted(sourceSession, owner, client.DefinitionHash) {
			return contracts.Binding{}, errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
		}
		// The client connects to the prepared Session address throughout the Run.
		return n.activate(ctx, workspace, device, owner, "run", sessionID, attemptID, saved.Revision, rules, &sourceSession,
			func(contracts.Binding) ([]store.Doc, error) { return n.explicitProxyGuardsLocked(ctx, sourceSession) }, nil, environmentPlan)
	}
	endpoint, err := n.ensureAttemptEndpoint(ctx, workspace, device, owner, sessionID, attemptID, client)
	if err != nil {
		return contracts.Binding{}, err
	}
	current, reused, err := n.reuseAndroidAttemptBinding(ctx, workspace, endpoint, saved.Revision, contracts.NetworkBindingScopeHash(rulesHash(rules), &environmentPlan.value))
	if err != nil {
		return current, err
	}
	if !reused {
		current, err = n.activate(ctx, workspace, device, owner, "run", sessionID, attemptID, saved.Revision, rules, nil, nil, endpoint, environmentPlan)
		if err != nil {
			return current, err
		}
	}
	return current, n.startAttemptCapture(ctx, workspace, current)
}
func (n *Netplane) activate(ctx context.Context, workspace, device, owner, scope, sessionID, revision, ruleRevision string, rules []Rule, expected *Session, guard func(contracts.Binding) ([]store.Doc, error), endpoint *attemptEndpoint, environment *networkEnvironment) (info contracts.Binding, err error) {
	defer func() { info.Environment = cloneNetworkEnvironment(info.Environment) }()
	if err = n.DB.DispatchError(); err != nil {
		return info, err
	}
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, rules)
	if err != nil {
		return info, err
	}
	owned := false
	defer func() {
		if !owned {
			plan.close()
		}
	}()
	n.mu.Lock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !listenerLive(l) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_NOT_CONFIGURED")
	}
	if l.session.SessionID != sessionID || l.session.WorkspaceID != workspace || scope == "manual" && sessionID != owner {
		n.mu.Unlock()
		return info, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	var session Session
	sessionRevision, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil {
		n.mu.Unlock()
		return info, err
	}
	// Reject an obsolete resume before planning a producer or draining any
	// connection. Rule generation alone does not change on borrow/restore.
	if expected != nil && !sameSessionControl(session, *expected) {
		n.mu.Unlock()
		return info, store.ErrConflict
	}
	if scope == "run" && (session.DeviceID != device || session.State != "paused" || session.Owner.RunID != owner ||
		l.current != nil && (l.current.Info.OwnerScope != "run" || l.current.Info.OwnerID != owner)) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_RUN_ADMISSION_CHANGED")
	}
	if scope == "run" && isExplicitProxyCapture(session) && (l.current != nil || len(l.pending) != 0 || len(l.endpoints) != 0) {
		n.mu.Unlock()
		return info, errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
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
	next := n.newBinding(device, sessionID, owner, scope, plan, revision, environment)
	next.Info.RuleRevision = ruleRevision
	var pins []contracts.NetworkMockStatePin
	if scope == "manual" {
		pins = session.MockStates
	}
	previous, sourceSession := l.current, l.session
	n.mu.Unlock()
	defer func() {
		if !owned {
			next.cancel()
		}
	}()
	next.Info.MockStates, err = n.prepareMockStates(ctx, workspace, next, pins)
	if err != nil {
		return next.Info, err
	}
	n.mu.Lock()
	if n.shuttingDown || n.listeners[sessionID] != l || !listenerLive(l) ||
		l.current != previous || !sameSessionControl(l.session, sourceSession) ||
		endpoint != nil && (l.endpoints[endpoint.info.AttemptID] != endpoint || endpoint.closing ||
			endpoint.info.State != "planned" && endpoint.info.State != "active" ||
			l.current != nil && l.current.Info.EndpointID != endpoint.info.EndpointID) ||
		scope == "manual" && len(l.endpoints) != 0 {
		n.mu.Unlock()
		return next.Info, errors.New("ACTIVATION_REPLACED")
	}
	if scope == "run" && endpoint == nil {
		next.Info.AttemptID = revision
	}
	if endpoint != nil {
		next.Info.AttemptID, next.Info.EndpointID = endpoint.info.AttemptID, endpoint.info.EndpointID
	}
	if scope == "manual" && l.session.MockSetID != "" && l.session.MockRevision != "" {
		next.Info.MockSetID = l.session.MockSetID
		next.Info.MockRevision = l.session.MockRevision
	}
	if scope == "manual" && endpoint == nil && previous != nil && previous.Info.OwnerScope == "manual" && previous.Info.OwnerID == sessionID &&
		session.Owner.Kind == "manual" && previous.Info.Revision != session.Generation && sourceGrant(sourceSession, previous.Info) == sourceGrant(session, next.Info) {
		info, err = n.publishRulesHeadLocked(ctx, l, previous, next, sessionRevision, guard)
		owned = err == nil
		n.mu.Unlock()
		if err == nil {
			n.retireRulesBinding(l, previous)
		}
		return info, err
	}
	resource := bindingResource(next.Info)
	if e := n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sessionRevision, ReadOnly: true}, {Kind: "binding", ID: next.Info.BindingID, Workspace: l.session.WorkspaceID, Value: next.Info}, {Kind: "closure", ID: resource.ResourceID, Workspace: l.session.WorkspaceID, Value: resource}}, "network.activation_planned", next.Info.BindingID, nil); e != nil {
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
	owned = true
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
			// The failed activation never published this producer. Retire
			// its exact runtime binding using the same closure path as a
			// completed attempt, even when the caller has been cancelled.
			cleanup, cancel := capturePersistence(ctx)
			defer cancel()
			closed, closeErr := n.closeSelectedBindings(cleanup, l, owner, func(b *runtimeBinding) bool { return b == next })
			if closed.BindingID != "" {
				info = closed
			}
			err = errors.Join(err, closeErr)
		}
	}()
	deadline := time.Now().Add(n.drain)
	drainContext, cancelDrain := context.WithDeadline(ctx, deadline)
	defer cancelDrain()
	idle := make(map[*boundConn]<-chan struct{}, len(connections))
	protocolDone := make(map[*boundConn]<-chan struct{}, len(connections))
	for _, c := range connections {
		idle[c] = c.beginDrain(drainContext)
		_ = c.SetWriteDeadline(deadline)
		protocolDone[c] = c.goAway()
		if protocolDone[c] == nil && c.isIdle() || c.upgraded.Load() {
			_ = c.Close()
		}
	}
	drained, terminated := int64(0), int64(0)
	for _, c := range connections {
		if !c.isIdle() {
			timer := time.NewTimer(time.Until(deadline))
			select {
			case <-idle[c]:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
		}
		if done := protocolDone[c]; done != nil {
			timer := time.NewTimer(time.Until(deadline))
			select {
			case <-done:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
		}
		if !c.isIdle() {
			terminated++
		}
		c.closeOwnedResource()
		drained++
	}
	for _, b := range old {
		b.stop()
		b.Transport.CloseIdleConnections()
	}
	// Socket close is not handler completion. Retain the old binding until all its producers and evidence buffers finish.
	closureTimer := time.NewTimer(2 * time.Second)
	defer closureTimer.Stop()
	for _, b := range old {
		select {
		case <-b.Active.done:
		case <-closureTimer.C:
			return next.Info, errors.New("ACTIVATION_UNRESOLVED")
		case <-ctx.Done():
			return next.Info, errors.New("ACTIVATION_UNRESOLVED")
		}
	}
	for _, c := range connections {
		select {
		case <-c.sourceWork.done:
		case <-closureTimer.C:
			return next.Info, errors.New("ACTIVATION_UNRESOLVED")
		case <-ctx.Done():
			return next.Info, errors.New("ACTIVATION_UNRESOLVED")
		}
		if err := c.sourceFailure(); err != nil {
			return next.Info, errors.Join(errors.New("ACTIVATION_UNRESOLVED"), err)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown || n.listeners[sessionID] != l || !listenerLive(l) || l.current != next || endpoint != nil && endpoint.closing {
		return next.Info, errors.New("ACTIVATION_REPLACED")
	}
	if cleanupErr := bindingCleanupResult(old); cleanupErr != nil {
		docs := []store.Doc{}
		for _, b := range old {
			if err := b.cleanupResult(); err != nil {
				b.Info.State, b.Info.Ready = "unresolved", false
				resource := bindingResource(b.Info)
				resource.Status, resource.Reason = "unresolved", err.Error()
				docs = append(docs, store.Doc{Kind: "binding", ID: b.Info.BindingID, Workspace: l.workspaceID, Value: b.Info}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: l.workspaceID, Value: resource})
			}
		}
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		writeErr := n.DB.Batch(persist, docs, "network.binding_cleanup_failed", next.Info.BindingID, nil)
		return next.Info, errors.Join(errors.New("ACTIVATION_UNRESOLVED"), cleanupErr, writeErr)
	}
	ready := next.Info
	ready.Ready, ready.State = true, "active"
	ready.Drained, ready.Terminated = drained, terminated
	docs := []store.Doc{}
	retiredBindings := make([]contracts.Binding, len(old))
	for i, b := range old {
		retired := b.Info
		retired.State, retired.Ready, retired.ClosedAt = "sealed", false, store.Now()
		retiredBindings[i] = retired
		docs = append(docs, store.Doc{Kind: "binding", ID: retired.BindingID, Workspace: l.session.WorkspaceID, Value: retired})
		closed := bindingResource(retired)
		closed.Status = "closed"
		closed.ProofRef = "sealed-binding:" + retired.BindingID
		docs = append(docs, store.Doc{Kind: "closure", ID: closed.ResourceID, Workspace: l.session.WorkspaceID, Value: closed})
	}
	if guard != nil {
		extra, e := guard(ready)
		if e != nil {
			return next.Info, e
		}
		docs = append(docs, extra...)
	}
	var stored contracts.NetworkAttemptEndpoint
	if endpoint != nil {
		endpointRevision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", endpoint.info.EndpointID, workspace, &stored)
		if err != nil || stored.State == "closed" || stored.State == "unresolved" {
			return next.Info, errors.New("NETWORK_ENDPOINT_CHANGED")
		}
		stored.BindingID, stored.State = next.Info.BindingID, "active"
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &endpointRevision})
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: ready.BindingID, Workspace: l.session.WorkspaceID, Value: ready})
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
	next.Info = ready
	if endpoint != nil {
		endpoint.info = stored
	}
	for i, b := range old {
		b.Info = retiredBindings[i]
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
	var source rulePublication
	if mockSetID != "" {
		if _, err := n.DB.GetInWorkspace(ctx, "mock_set", mockSetID, workspace, &source); err != nil {
			return Session{}, err
		}
		if source.WorkspaceID != workspace || source.RuleRevision == "" || source.RulesHash != rulesHash(rules) {
			return Session{}, errors.New("NETWORK_RULE_REVISION_MISMATCH")
		}
	} else {
		saved, err := n.materializeRules(ctx, workspace, "manual-edit:"+id+":"+generation, rules)
		if err != nil {
			return Session{}, err
		}
		source.RuleRevision = saved.Revision
	}
	guards, err := n.mockHeadGuards(ctx, workspace, source.StatePins[id])
	if err != nil {
		return Session{}, err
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
	if isHostRouteCapture(s) {
		s.Capture.Facts.TrafficVerified = false
		s.Capture.UpdatedAt = store.Now()
	}
	s.Generation = strconv.FormatUint(num+1, 10)
	s.Rules = rules
	s.RuleRevision, s.MockStates = source.RuleRevision, source.StatePins[id]
	s.RulesHash = rulesHash(rules)
	s.MockSetID, s.MockRevision = mockSetID, ""
	if mockSetID != "" {
		s.MockRevision = s.RulesHash
	}
	if wasActive {
		s.State = "paused"
	}
	guards = append(guards, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &workspaceRevision, ReadOnly: true}, store.Doc{Kind: "network_session", ID: id, Workspace: workspace, Value: s, Expected: &rev})
	if e = n.DB.Batch(ctx, guards, "network.rules_edited", id, nil); e != nil {
		n.mu.Unlock()
		return s, e
	}
	if listener := n.listeners[s.SessionID]; listener != nil && listener.session.SessionID == id {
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
func (n *Netplane) apply(ctx context.Context, workspace string, sessionIDs []string, expected map[string]string, saved RuleRevision, workspaceRevision int64, selections []contracts.NetworkMockStateSelection) (map[string]any, error) {
	rules := saved.Rules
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
	pins, err := n.applicationMockStates(ctx, workspace, saved, sessionIDs, selections)
	if err != nil {
		return nil, err
	}
	mockSetID := store.ID("mockset")
	revision := rulesHash(rules)
	set := map[string]any{"mockSetId": mockSetID, "workspaceId": workspace, "revision": revision, "ruleRevision": saved.Revision, "statePins": pins, "rulesHash": revision, "rules": rules, "sessionIds": sessionIDs, "state": "pending", "createdAt": store.Now()}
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
	receipt := map[string]any{"mockSetId": mockSetID, "revision": revision, "ruleRevision": saved.Revision, "statePins": pins, "rulesHash": revision, "state": state, "results": results}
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
		a.Generation == b.Generation && a.State == b.State && a.BindingID == b.BindingID && a.Owner == b.Owner && a.Capture.ScopeHash == b.Capture.ScopeHash && a.Capture.GrantedRunID == b.Capture.GrantedRunID &&
		a.RulesHash == b.RulesHash && a.MockSetID == b.MockSetID && a.MockRevision == b.MockRevision &&
		a.RuleRevision == b.RuleRevision && slices.Equal(a.MockStates, b.MockStates) &&
		a.RouteID == b.RouteID && a.Capture.Facts.HostCaptureID == b.Capture.Facts.HostCaptureID && a.Capture.Facts.NativeCaptureID == b.Capture.Facts.NativeCaptureID && a.Capture.Facts.HostRouteID == b.Capture.Facts.HostRouteID && a.Capture.Facts.HostRouteAttachmentID == b.Capture.Facts.HostRouteAttachmentID && a.Address == b.Address && a.SourceAddress == b.SourceAddress && !a.RulesOmitted && !b.RulesOmitted
}

func (n *Netplane) Borrow(ctx context.Context, workspace, sessionID, device, run string) (selected string, resultErr error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, sessionID)
	if lifecycleErr != nil {
		return "", lifecycleErr
	}
	defer release()
	before, captureErr := captureCurrentSession(ctx, n, workspace, sessionID)
	if captureErr != nil {
		return "", captureErr
	}
	if before.Owner.Kind != "manual" || before.DeviceID != device {
		return "", errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if err := n.captureRunAdmissionLocked(ctx, before, run); err != nil {
		return "", err
	}
	if !isHostRouteCapture(before) && !isExplicitProxyCapture(before) && before.Capture.Facts.Platform == "android" {
		routing, err := n.readCaptureRouting(ctx, before)
		if err != nil {
			return "", err
		}
		if routing.Permission != "granted" {
			capture := before.Capture
			capture.State, capture.Facts.Permission = "authorization_required", "required"
			updated, persistErr := n.saveSessionCapture(ctx, before, capture, "network.capture_permission_revoked")
			return "", errors.Join(&CapturePreparationError{Session: updated, Code: "NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED"}, persistErr)
		}
	}
	if err := n.suspendSessionCapture(ctx, before); err != nil {
		return "", err
	}
	if isHostRouteCapture(before) {
		defer func() {
			if selected == "" {
				cleanup, cancel := capturePersistence(ctx)
				defer cancel()
				resultErr = errors.Join(resultErr, n.rollbackHostRouteBorrow(cleanup, before, run))
			}
		}()
		if err := n.borrowHostRoute(ctx, before, run); err != nil {
			return "", err
		}
	}
	if err := n.DB.DispatchError(); err != nil {
		return "", err
	}
	wsRevision, days, e := n.snapshotPolicy(ctx, workspace)
	if e != nil {
		return "", e
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if n.shuttingDown {
		n.mu.Unlock()
		return "", errors.New("NETWORK_STOPPING")
	}
	if l == nil {
		n.mu.Unlock()
		return "", errors.New("NETWORK_SESSION_NOT_CONFIGURED")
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
	if sessionID == "" || s.SessionID != sessionID || device == "" || s.DeviceID != device {
		n.mu.Unlock()
		return "", errors.New("NETWORK_SESSION_DEVICE_MISMATCH")
	}
	if !listenerLive(l) || s.State != "active" {
		n.mu.Unlock()
		return "", errors.New("MANUAL_NETWORK_BUSY")
	}
	if !isHostRouteCapture(s) && s.RouteID != "" {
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
	if e := n.captureRunAdmissionLocked(ctx, s, run); e != nil {
		n.mu.Unlock()
		return "", e
	}
	captureGuards, e := n.captureAdmissionLocked(ctx, s)
	if e != nil {
		n.mu.Unlock()
		return "", e
	}
	if isHostRouteCapture(s) {
		var lease hostRouteRun
		if _, e = n.DB.GetInWorkspace(ctx, "host_route_run", s.SessionID+":"+run, workspace, &lease); e != nil {
			n.mu.Unlock()
			return "", e
		}
		captureGuards = append(captureGuards, n.HostRoutes.CaptureLeaseGuards(lease.Selection, lease.LeaseID)...)
	}
	snapshot, e := n.snapshotFor(ctx, s, "borrow", "sealing", run, days)
	if e != nil {
		n.mu.Unlock()
		return "", e
	}
	snapshot.InFlight = l.current.Active.Load()
	s.State = "paused"
	s.Handover.ManualOwner = s.Owner
	s.Handover.RunOwner = contracts.NetworkSessionOwner{Kind: "run", RunID: run, DefinitionHash: s.Capture.Scope.Authority.DefinitionHash}
	s.Handover.SnapshotID = snapshot.SnapshotID
	s.Capture.GrantedRunID = run
	s.Owner = contracts.NetworkSessionOwner{Kind: "run", RunID: run, DefinitionHash: s.Capture.Scope.Authority.DefinitionHash}
	restore := contracts.ResourceClosure{ResourceID: run + ":restore:" + s.SessionID, Kind: "manual_network_restore", OwnerScope: "run", OwnerID: run, DeviceID: device, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"snapshotId": snapshot.SnapshotID}}
	if e = n.DB.Batch(ctx, append(captureGuards, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Value: s, Expected: &rev}, store.Doc{Kind: "closure", ID: restore.ResourceID, Workspace: workspace, Value: restore}, store.Doc{Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: workspace, Value: snapshot, CreateOnly: true}), "network.borrowed", s.SessionID, map[string]any{"snapshotId": snapshot.SnapshotID}); e != nil {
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

	hasListener := n.listeners[s.SessionID] != nil
	listenerMatches := !hasListener || n.listeners[s.SessionID].session.SessionID == s.SessionID
	n.mu.Unlock()
	if e != nil {
		return Session{}, e
	}
	if isHostRouteCapture(s) && s.Owner.Kind == "run" {
		return n.resumeHostRouteRun(ctx, workspace, expected)
	}
	if !sameSessionControl(s, expected) {
		return Session{}, store.ErrConflict
	}
	retiredIOSPacket := false
	if s.State == "unresolved" && s.Owner.Kind == "run" && isIOSPacketCapture(s) && s.Capture.Facts.NativeCaptureID != "" && n.IOSPacketCapture != nil {
		r, _, err := n.IOSPacketCapture.record(ctx, workspace, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return s, err
		}
		retiredIOSPacket = r.Closed && r.RunID == s.Owner.RunID && r.Plan.Owner.NetworkSessionID == s.SessionID &&
			r.Plan.Owner.DeviceID == s.DeviceID && iosPacketSourceRetirementComplete(r)
	}
	retiredHarmonyListener := hasListener && listenerMatches && s.State == "unresolved" && s.Owner.Kind == "run" && s.Capture.Facts.Platform == "harmony" && s.Capture.Facts.SourceTermination != nil
	if retiredIOSPacket || retiredHarmonyListener {
		// Source retirement fences the borrowed session before stopping its
		// tunnel. Complete that session's configuration and route closure before
		// the existing listener-free return consumes the borrow.
		if err := n.closeSession(ctx, workspace, s.SessionID, true); err != nil {
			return s, err
		}
		n.mu.Lock()
		_, e = n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &s)
		hasListener = n.listeners[s.SessionID] != nil
		listenerMatches = !hasListener || n.listeners[s.SessionID].session.SessionID == s.SessionID
		n.mu.Unlock()
		if e != nil {
			return s, e
		}
		if retiredIOSPacket {
			expected.State = "paused"
			if hasListener || !sameSessionControl(s, expected) {
				return s, store.ErrConflict
			}
		}
	}
	retiredHarmony := !hasListener && (s.State == "unresolved" || s.State == "paused") && s.Owner.Kind == "run" && s.Capture.Facts.Platform == "harmony" && s.Capture.Facts.SourceTermination != nil
	if retiredHarmony {
		if _, _, err := n.retiredHarmonyResumeFacts(ctx, s); err != nil {
			return s, err
		}
	}
	if s.State != "paused" && !retiredHarmony {
		return s, errors.New("SESSION_NOT_PAUSED")
	}
	if !listenerMatches {
		return s, errors.New("NETWORK_BUSY")
	}
	if !hasListener {
		original := s
		if isHostRouteCapture(s) {
			return s, errors.New("HOST_ROUTE_CAPTURE_RECONCILIATION_REQUIRED")
		}
		// Engine loss invalidates the listener/client lifetime. Restore original
		// resources, but never resurrect capture under a new address/generation.
		if e = n.closeHostCaptureSessionCapture(ctx, workspace, s.SessionID, true); e != nil {
			return s, e
		}
		if e = n.CloseIOSPreparations(ctx, workspace, s.SessionID); e != nil {
			return s, e
		}
		if retiredHarmony {
			// The verified source is already retired. Close its carrier route
			// without rewriting the control snapshot used to return the borrow.
			e = n.HarmonyCapture.Close(ctx, workspace, s.Capture.Facts.NativeCaptureID)
		} else {
			e = n.closeHarmonySessionCapture(ctx, workspace, s.SessionID, true)
		}
		if e != nil {
			return s, e
		}
		if e = n.closeAndroidCapture(ctx, workspace, s.SessionID, true); e != nil {
			return s, e
		}
		if e = n.closeSessionAttemptCaptures(ctx, workspace, s.SessionID, true); e != nil {
			return s, e
		}
		if e = n.closeIOSPacketSessionCapture(ctx, workspace, s.SessionID, true); e != nil {
			return s, e
		}
		if retiredHarmony {
			if e = n.closeRetiredSessionRoute(ctx, original); e != nil {
				return s, e
			}
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		rev, e = n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &s)
		if e != nil {
			return s, e
		}
		original.State = s.State
		if n.listeners[s.SessionID] != nil || (s.State != "paused" && s.State != "unresolved") || !sameSessionControl(s, original) {
			return s, store.ErrConflict
		}
		var closureGuards []store.Doc
		if retiredHarmony {
			s.Capture, closureGuards, e = n.retiredHarmonyResumeFacts(ctx, s)
			if e != nil {
				return s, e
			}
		} else {
			s.Capture, e = n.captureClosureFacts(ctx, s)
			if e != nil {
				return s, e
			}
		}
		principal := sessionPrincipal(s)
		s.State = "ended"
		s.Capture.State = "closed"
		s.Capture.GrantedRunID = ""
		s.Owner = contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: principal}
		e = n.DB.Batch(ctx, append(closureGuards, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Value: s, Expected: &rev}), "network.original_environment_restored", s.SessionID, nil)
		return s, e
	}
	var final Session
	_, e = n.activate(ctx, workspace, s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, s.RuleRevision, s.Rules, &expected, func(binding contracts.Binding) ([]store.Doc, error) {
		var latest Session
		rev, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &latest)
		if err != nil {
			return nil, err
		}
		if !sameSessionControl(latest, expected) {
			return nil, store.ErrConflict
		}
		latest.State = "active"
		latest.Capture.GrantedRunID = ""
		latest.Owner = contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: sessionPrincipal(latest)}
		if isHostRouteCapture(latest) {
			latest.Capture.Facts.TrafficVerified = false
			latest.Capture.UpdatedAt = store.Now()
		}
		latest.BindingID = binding.BindingID
		latest.MockSetID, latest.MockRevision = binding.MockSetID, binding.MockRevision
		latest.RuleRevision, latest.MockStates = binding.RuleRevision, binding.MockStates
		latest.RulesHash = rulesHash(latest.Rules)
		final = latest
		return []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Value: latest, Expected: &rev}}, nil
	}, nil, &networkEnvironment{})
	if e != nil {
		return s, e
	}
	// activate publishes the final session while holding n.mu; no later owner
	// may be overwritten here after its critical section has ended.
	return n.settleManualCapture(ctx, final.Owner, final)
}

func (n *Netplane) BindingFlows(ctx context.Context, workspace, binding string) ([]contracts.Flow, error) {
	return n.storedFlows(ctx, workspace, binding)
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
			binding.admission.Lock()
			found := binding.ruleIDs[ruleID] || binding.dynamic != nil && binding.dynamic.knownIDs[ruleID]
			binding.admission.Unlock()
			return found, nil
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
	if n.shuttingDown && n.shutdownErrorLocked() == nil {
		n.mu.Unlock()
		return nil
	}
	n.shuttingDown = true
	sessions := []Session{}
	for _, l := range n.listeners {
		sessions = append(sessions, l.session)
	}
	n.mu.Unlock()
	var result error
	for _, session := range sessions {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ctx = context.WithValue(ctx, androidCaptureCleanupKey{}, true)
		closeErr := n.closeSession(ctx, session.WorkspaceID, session.SessionID, true)
		result = errors.Join(result, closeErr)
		cancel()
		if closeErr != nil {
			local, done := context.WithTimeout(context.Background(), 10*time.Second)
			result = errors.Join(result, n.stopSessionHost(local, session.SessionID))
			done()
		}
	}
	local, done := context.WithTimeout(context.Background(), 10*time.Second)
	result = errors.Join(result, n.stopHostCaptureBridges(local), n.stopCaptureCarrierHosts(local), n.closeCaptureObservers(local))
	done()
	n.mu.Lock()
	localErr := n.shutdownErrorLocked()
	n.mu.Unlock()
	if localErr != nil {
		return errors.Join(result, localErr)
	}
	if result != nil {
		slog.Warn("Network host producers closed; remote cleanup remains pending", "error", result)
	}
	return nil
}

// A host can stop with durable remote-route obligations. It cannot stop while
// any listener, connection or accepted request can still produce local work.
// Caller holds n.mu; stopped bindings have permanently closed admission.
func (n *Netplane) shutdownErrorLocked() error {
	if len(n.hostCaptureBridges) != 0 {
		return errors.New("HOST_CAPTURE_BRIDGE_CLOSE_UNCONFIRMED")
	}
	if len(n.captureObservers) != 0 {
		return errors.New("NETWORK_CAPTURE_OBSERVER_STILL_ACTIVE")
	}
	if !n.shuttingDown {
		return errors.New("NETWORK_ADMISSION_STILL_OPEN")
	}
	for _, carrier := range n.carriers {
		retired := carrier.retired != nil && carrier.retired.ListenerClosed && carrier.retired.SocketClosed && carrier.retired.TunnelRetired && carrier.retired.ProducersRetired
		if !retired && (carrier.host == nil || !carrier.host.Snapshot().ProducersRetired) {
			return errors.New("NETWORK_CAPTURE_CARRIER_PRODUCER_STILL_ACTIVE")
		}
	}
	closed := func(done <-chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	for _, l := range n.listeners {
		if !l.retiring || l.closing || !closed(l.serveDone) || len(l.conns) != 0 {
			return errors.New("NETWORK_PRODUCER_STILL_ACTIVE")
		}
		bindings := append([]*runtimeBinding{l.current}, l.pending...)
		for _, e := range l.endpoints {
			if e.closing || !closed(e.done) {
				return errors.New("NETWORK_PRODUCER_STILL_ACTIVE")
			}
			bindings = append(bindings, e.current)
		}
		for _, b := range bindings {
			if b != nil && (b.ctx.Err() == nil || b.Active.Load() != 0) {
				return errors.New("NETWORK_PRODUCER_STILL_ACTIVE")
			}
		}
	}
	return nil
}
