package netplane

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type sessionLifecycleState struct {
	active  bool
	closing bool
	done    chan struct{}
	err     error
}

type sessionLifecycleContextKey struct{}
type sessionLifecycleCloseContextKey struct{}

// beginSessionLifecycleOperation admits exactly one mutation for a Session.
// Nested operations reached through the same context are part of the original
// mutation and do not acquire a second permit. Unlike a non-reentrant mutex,
// this gate never strands a callback that re-enters the lifecycle.
func (n *Netplane) beginSessionLifecycleOperation(ctx context.Context, id string) (context.Context, func(), error) {
	if id == "" {
		return ctx, func() {}, errors.New("NETWORK_SESSION_ID_REQUIRED")
	}
	if current, _ := ctx.Value(sessionLifecycleContextKey{}).(string); current == id {
		return ctx, func() {}, nil
	}
	n.mu.Lock()
	if n.shuttingDown {
		n.mu.Unlock()
		return ctx, func() {}, errors.New("NETWORK_STOPPING")
	}
	if n.sessionLifecycle == nil {
		n.sessionLifecycle = map[string]*sessionLifecycleState{}
	}
	state := n.sessionLifecycle[id]
	if state == nil {
		state = &sessionLifecycleState{}
		n.sessionLifecycle[id] = state
	}
	switch {
	case state.closing:
		n.mu.Unlock()
		return ctx, func() {}, errors.New("NETWORK_SESSION_CLOSING")
	case state.active:
		n.mu.Unlock()
		return ctx, func() {}, errors.New("NETWORK_SESSION_OPERATION_IN_PROGRESS")
	}
	state.active = true
	n.mu.Unlock()
	released := false
	release := func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if released {
			return
		}
		released = true
		current := n.sessionLifecycle[id]
		if current != state {
			return
		}
		state.active = false
		if !state.closing {
			delete(n.sessionLifecycle, id)
		}
	}
	return context.WithValue(ctx, sessionLifecycleContextKey{}, id), release, nil
}

// beginSessionLifecycleClose installs the exclusive close fence. An in-flight
// operation is rejected immediately instead of teaching callers to wait behind
// device I/O. A concurrent close waits on the same result outside n.mu.
func (n *Netplane) beginSessionLifecycleClose(ctx context.Context, id string) (*sessionLifecycleState, bool, error) {
	if current, _ := ctx.Value(sessionLifecycleCloseContextKey{}).(string); current == id {
		return nil, false, errors.New("NETWORK_SESSION_CLOSE_IN_PROGRESS")
	}
	n.mu.Lock()
	if n.sessionLifecycle == nil {
		n.sessionLifecycle = map[string]*sessionLifecycleState{}
	}
	state := n.sessionLifecycle[id]
	if state == nil {
		state = &sessionLifecycleState{}
		n.sessionLifecycle[id] = state
	}
	if state.active {
		n.mu.Unlock()
		return nil, false, errors.New("NETWORK_SESSION_OPERATION_IN_PROGRESS")
	}
	if state.closing {
		done := state.done
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-done:
			return nil, false, state.err
		}
	}
	state.closing = true
	state.done = make(chan struct{})
	n.mu.Unlock()
	return state, true, nil
}

func markSessionLifecycleClose(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionLifecycleCloseContextKey{}, id)
}

func (n *Netplane) finishSessionLifecycleClose(id string, state *sessionLifecycleState, result error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if current := n.sessionLifecycle[id]; current != state {
		return
	}
	state.err = result
	state.closing = false
	close(state.done)
	if !state.active {
		delete(n.sessionLifecycle, id)
	}
}

// NetworkTestLifecycle is the single owner of the NetworkTestSession state
// machine. It is computed from the persisted Session and the current device
// facts on every read; nothing here is stored as a separate static field, so
// an Engine restart, a lost carrier or a new boot are reflected without a
// migration or a second lifecycle record.
//
//	preparing -> authorization_required -> ca_required -> ready <-> borrowed
//	ready|borrowed -> carrier_lost -> rebinding -> ready|borrowed
//	rebinding (boot/identity changed) | closing | unresolved -> cut_pending -> closed
type NetworkTestLifecycle struct {
	State    string
	Code     string
	Recovery contracts.NetworkTestSessionRecovery
}

// Admits reports whether device input may be dispatched under this Session.
// carrier_lost, rebinding and cut_pending pause only this device lane.
func (l NetworkTestLifecycle) Admits() bool { return l.State == "ready" || l.State == "borrowed" }

// AdmissionError is the one error a caller receives when the Session cannot
// admit device input. It is always the lifecycle code, never a generic busy.
func (l NetworkTestLifecycle) AdmissionError() error {
	if l.Admits() {
		return nil
	}
	if l.Code != "" {
		return errors.New(l.Code)
	}
	return errors.New("NETWORK_TEST_SESSION_" + strings.ToUpper(l.State))
}

// transportLive reports whether this Engine process still serves the Session
// listener. After an Engine restart no listener exists, so every persisted
// non-ended Session is a lost carrier until it is rebound; this is computed,
// never written as a separate restart record.
func (n *Netplane) transportLive(sessionID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.shuttingDown && listenerLive(n.listeners[sessionID])
}

// closureLive reports whether this Engine process is executing a closure for
// the Session right now. It is memory-only: a persisted closing/unresolved
// state without a live closer is an interrupted closure, never "pending".
func (n *Netplane) closureLive(sessionID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closuresInFlight[sessionID] > 0 {
		return true
	}
	l := n.listeners[sessionID]
	return l != nil && (l.closing || l.captureRestoring)
}

// beginClosure marks one in-process closure of the Session. The returned
// release must run when that closure returns, whatever its outcome.
func (n *Netplane) beginClosure(sessionID string) func() {
	n.mu.Lock()
	if n.closuresInFlight == nil {
		n.closuresInFlight = map[string]int{}
	}
	n.closuresInFlight[sessionID]++
	n.mu.Unlock()
	return func() {
		n.mu.Lock()
		if n.closuresInFlight[sessionID]--; n.closuresInFlight[sessionID] <= 0 {
			delete(n.closuresInFlight, sessionID)
		}
		n.mu.Unlock()
	}
}

// NetworkTestLifecycle is the single entry for API projection and Run
// admission: both read the same device facts and the same live transport.
func (n *Netplane) NetworkTestLifecycle(ctx context.Context, s Session) (NetworkTestLifecycle, contracts.Device, bool, error) {
	var d contracts.Device
	found := true
	if s.DeviceID == "" {
		found = false
	} else if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return NetworkTestLifecycle{}, d, false, err
		}
		found = false
	}
	return ComputeNetworkTestLifecycle(s, d, found, n.transportLive(s.SessionID), n.closureLive(s.SessionID)), d, found, nil
}

// ConfigurationPlanReviewError is the one typed authorize failure meaning "the
// exact reviewed configuration plan hash has not been presented yet". It is not
// an authorization failure: the prepared Session stays open and is computed as
// authorization_required. Every other authorize error is a real failure.
type ConfigurationPlanReviewError struct{ Code string }

func (e *ConfigurationPlanReviewError) Error() string { return e.Code }

const (
	codeIOSPacketPlanReview    = "IOS_PACKET_EXACT_CONFIGURATION_PLAN_AUTHORIZATION_REQUIRED"
	codeIOSHostProxyPlanReview = "IOS_HOST_PROXY_EXACT_CONFIGURATION_PLAN_AUTHORIZATION_REQUIRED"
)

// authorizationRequiredCode computes the exact reason a prepared capture is
// waiting for approval from the persisted scope, so every read reports the same
// code the authorize call returned; nothing is stored as a static override.
func authorizationRequiredCode(s Session) string {
	c := s.Capture
	switch {
	case isIOSPacketCapture(s):
		return codeIOSPacketPlanReview
	case c.Facts.Platform == "ios" && c.Facts.IosPlanID != "" &&
		c.Scope.Requested.Kind == "shared-host" && c.Scope.Authority.Kind == "manual":
		return codeIOSHostProxyPlanReview
	}
	return "NETWORK_CAPTURE_AUTHORIZATION_REQUIRED"
}

// NetworkTestAuthorization projects the exact review pair required by the
// existing network.authorize operation. Each current iOS source has one
// explicit plan hash; missing or ambiguous facts are an API error.
func NetworkTestAuthorization(s Session) (*contracts.NetworkTestSessionAuthorization, error) {
	if s.Capture.State != "authorization_required" {
		return nil, nil
	}
	c := s.Capture
	var planHash string
	switch authorizationRequiredCode(s) {
	case codeIOSPacketPlanReview:
		if c.Facts.IosPacketTunnelPlan == nil {
			return nil, errors.New("NETWORK_TEST_SESSION_AUTHORIZATION_PACKET_PLAN_MISSING")
		}
		planHash = c.Facts.IosPacketTunnelPlanHash
	case codeIOSHostProxyPlanReview:
		host := c.Facts.HostProxyConfiguration
		if host == nil {
			return nil, errors.New("NETWORK_TEST_SESSION_AUTHORIZATION_HOST_PLAN_MISSING")
		}
		planHash = host.Plan.Hash
	default:
		return nil, nil
	}
	if c.ScopeHash == "" || strings.TrimSpace(planHash) != planHash || len(planHash) != 64 {
		return nil, errors.New("NETWORK_TEST_SESSION_AUTHORIZATION_FACTS_INVALID")
	}
	for _, value := range planHash {
		if (value < '0' || value > '9') && (value < 'a' || value > 'f') {
			return nil, errors.New("NETWORK_TEST_SESSION_AUTHORIZATION_FACTS_INVALID")
		}
	}
	return &contracts.NetworkTestSessionAuthorization{
		ScopeHash:             c.ScopeHash,
		ConfigurationPlanHash: planHash,
	}, nil
}

// ComputeNetworkTestLifecycle derives the one external state. deviceFound is
// false when the device record no longer exists (it is then treated as a lost
// carrier, never as proof that the old source stopped). transportLive is false
// after an Engine restart or a dead listener: the same Session is then
// carrier_lost, not a second restart branch.
func ComputeNetworkTestLifecycle(s Session, d contracts.Device, deviceFound, transportLive, closureLive bool) NetworkTestLifecycle {
	c := s.Capture
	// A Mock-only Session has no capture source; it still needs the device,
	// control channel and live transport, but no capture grant.
	captured := c.State != ""
	l := NetworkTestLifecycle{Recovery: networkTestRecovery(s, closureLive)}
	switch {
	case s.State == "ended":
		l.State = "closed"
		return l
	case s.State == "closing" || s.State == "unresolved" || c.State == "closing" || c.State == "closed" || c.State == "unresolved":
		l.State, l.Code = "cut_pending", l.Recovery.CutCode
		return l
	case c.State == "planned" || c.State == "preparing":
		l.State = "preparing"
		return l
	case captured && (c.State == "authorization_required" || c.ScopeHash == "" || c.Grant.ScopeHash != c.ScopeHash):
		l.State, l.Code = "authorization_required", authorizationRequiredCode(s)
		return l
	}
	scope := c.Scope
	if !deviceFound || d.DeviceID != s.DeviceID || d.Presence.Status != "present" {
		l.State, l.Code = "carrier_lost", "DEVICE_NOT_PRESENT"
		return l
	}
	// Identity and boot are frozen at bind. A different identity or a new boot
	// can never be adopted by rebinding: the prior source must be cut first.
	if scope.DeviceIdentity != "" && d.PlatformIdentityRef != scope.DeviceIdentity {
		l.State, l.Code = "cut_pending", "DEVICE_IDENTITY_CHANGED"
		return l
	}
	if scope.BootIdentity != "" && d.BootIdentity != scope.BootIdentity {
		l.State, l.Code = "cut_pending", "DEVICE_BOOT_CHANGED"
		return l
	}
	if d.Control.Status != "connected" {
		l.State, l.Code = "carrier_lost", "DEVICE_CONTROL_NOT_CONNECTED"
		return l
	}
	if !transportLive {
		l.State, l.Code = "carrier_lost", "NETWORK_TRANSPORT_NOT_SERVING"
		return l
	}
	// Same identity and boot on a new carrier/connection generation: rebind
	// the endpoint under the unchanged scope and grant.
	// The bound generation is the frozen scope generation until a rebind
	// advances the fact; a rebind in progress stays rebinding until its route
	// and real traffic are verified again.
	if bound := boundConnectionGeneration(s); bound != "" && d.ConnectionGeneration != bound || c.Facts.RebindState == "verifying" {
		l.State, l.Code = "rebinding", "DEVICE_CARRIER_REBINDING"
		if c.Facts.RebindState == "verifying" && c.Facts.RebindErrorCode != "" {
			l.Code = c.Facts.RebindErrorCode
		}
		return l
	}
	if c.State == "suspended" {
		l.State, l.Code = "carrier_lost", "NETWORK_CAPTURE_SUSPENDED"
		return l
	}
	if l.Recovery.Cut != "clear" {
		l.State, l.Code = "cut_pending", l.Recovery.CutCode
		return l
	}
	if ca := NetworkTestCA(s); c.Scope.Authority.Kind == "definition" && ca.State == "not_ready" {
		l.State, l.Code = "ca_required", ca.Code
		return l
	}
	if s.Owner.Kind == "run" {
		l.State = "borrowed"
	} else {
		l.State = "ready"
	}
	return l
}

// closureOutcome is the only constructor of the explicit Cut/Evidence fact.
// It is written by the closure owner that observed the effects; cutErr is a
// still-possible local or device-side effect, evidenceErr is history only.
func closureOutcome(cutErr, evidenceErr error) contracts.NetworkTestSessionRecovery {
	r := contracts.NetworkTestSessionRecovery{Cut: "clear", Evidence: "complete"}
	if cutErr != nil {
		r.Cut, r.CutCode = "blocked", firstCode(cutErr, "CUT_DEVICE_SOURCE_EFFECT_UNRESOLVED")
	}
	if evidenceErr != nil {
		r.Evidence, r.EvidenceCode = "gap", firstCode(evidenceErr, "EVIDENCE_INCOMPLETE")
	}
	return r
}

// firstCode keeps the leading stable code of a joined error for projection.
func firstCode(err error, fallback string) string {
	code, _, _ := strings.Cut(err.Error(), "\n")
	if code = strings.TrimSpace(code); code == "" {
		return fallback
	}
	return code
}

// networkTestRecovery reads the explicit outcome written at closure. The Cut
// is pending only while this Engine actually runs a closer for the Session.
// A persisted closing/unresolved state without a live closer (Engine restart,
// crashed closer) is an interrupted closure: it reports the recorded Cut when
// one exists, otherwise blocked with CUT_CLOSURE_INTERRUPTED, which the same
// formal stop/cleanup re-drives through every closer. It is never a permanent
// pending. Evidence is taken only from the recorded outcome and never fences.
func networkTestRecovery(s Session, closureLive bool) contracts.NetworkTestSessionRecovery {
	c := s.Capture
	recorded := c.Facts.ClosureOutcome
	r := contracts.NetworkTestSessionRecovery{Cut: "clear", Evidence: "complete"}
	if recorded.Evidence == "gap" {
		r.Evidence, r.EvidenceCode = "gap", recorded.EvidenceCode
	}
	closing := s.State == "closing" || s.State == "unresolved" || c.State == "closing"
	switch {
	case closing && closureLive:
		r.Cut, r.CutCode = "pending", "CUT_LOCAL_CLOSURE_RUNNING"
	case recorded.Cut == "blocked":
		r.Cut, r.CutCode = "blocked", recorded.CutCode
	case closing:
		r.Cut, r.CutCode = "blocked", "CUT_CLOSURE_INTERRUPTED"
	case c.State == "unresolved" && recorded.Cut != "clear":
		r.Cut, r.CutCode = "blocked", "CUT_DEVICE_SOURCE_EFFECT_UNRESOLVED"
	}
	return r
}

// NetworkTestCA projects the single Vilox CA trust facts with the unified
// codes. Installed, system trust and actual App acceptance stay independent.
func NetworkTestCA(s Session) contracts.NetworkTestCapabilityState {
	f := s.Capture.Facts
	switch {
	case strings.Contains(f.ErrorCode, "FINGERPRINT") || strings.Contains(f.ErrorCode, "CA_HASH") || strings.Contains(f.ErrorCode, "CA_MISMATCH"):
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "CA_FINGERPRINT_MISMATCH"}
	case s.Capture.State == "" || isHostRouteCapture(s) && f.HostRouteTransport == "http":
		return contracts.NetworkTestCapabilityState{State: "not_required"}
	case isHostRouteCapture(s) && f.HostRouteTransport != "https":
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "HOST_ROUTE_CAPTURE_TRANSPORT_UNCONFIRMED"}
	case !f.TrustVerified:
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "CA_TRUST_UNVERIFIED"}
	}
	return contracts.NetworkTestCapabilityState{State: "ready"}
}

// NetworkTestWireless projects the carrier currently selected for the same
// device identity (the one whose debug target the device uses). A wireless
// carrier is a replaceable transport, never an owner. When no carrier carries
// the selected target but a wireless one is known, the selection was lost.
func NetworkTestWireless(d contracts.Device, deviceFound bool) contracts.NetworkTestCapabilityState {
	if !deviceFound {
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "WIRELESS_CARRIER_LOST"}
	}
	wireless := func(kind string) bool { return kind == "wifi" || kind == "network" }
	var selected *contracts.DeviceCarrier
	anyWireless := false
	for i := range d.Presence.Carriers {
		carrier := &d.Presence.Carriers[i]
		anyWireless = anyWireless || wireless(carrier.Kind)
		if carrier.DebugTarget != d.DebugTarget || d.DebugTarget == "" {
			continue
		}
		if selected == nil || selected.State != "available" && carrier.State == "available" {
			selected = carrier
		}
	}
	switch {
	case selected == nil && anyWireless:
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "WIRELESS_CARRIER_LOST"}
	case selected == nil || !wireless(selected.Kind):
		return contracts.NetworkTestCapabilityState{State: "not_required"}
	case selected.State != "available":
		return contracts.NetworkTestCapabilityState{State: "not_ready", Code: "WIRELESS_CARRIER_LOST"}
	}
	return contracts.NetworkTestCapabilityState{State: "ready"}
}
