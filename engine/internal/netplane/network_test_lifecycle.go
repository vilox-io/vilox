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

// NetworkTestLifecycle is computed from the live Session listener and current
// device facts on every read.
//
//	ready <-> borrowed; a missing device or listener is carrier_lost.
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
// listener.
func (n *Netplane) transportLive(sessionID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.shuttingDown && listenerLive(n.listeners[sessionID])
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
	return ComputeNetworkTestLifecycle(s, d, found, n.transportLive(s.SessionID), false), d, found, nil
}

// ComputeNetworkTestLifecycle derives the one external state. deviceFound is
// false when the device record no longer exists (it is then treated as a lost
// carrier, never as proof that the old source stopped). transportLive is false
// after an Engine restart or a dead listener: the same Session is then
// carrier_lost, not a second restart branch.
func ComputeNetworkTestLifecycle(s Session, d contracts.Device, deviceFound, transportLive, closureLive bool) NetworkTestLifecycle {
	c := s.Capture
	l := NetworkTestLifecycle{}
	switch {
	case s.State == "ended":
		l.State = "closed"
		return l
	case s.State == "closing":
		l.State, l.Code = "cut_pending", "CUT_LOCAL_CLOSURE_RUNNING"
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

// NetworkTestCA projects the single Vilox CA trust facts with the unified
// codes. The device Session does not prepare capture, so no trust is required.
func NetworkTestCA(s Session) contracts.NetworkTestCapabilityState {
	return contracts.NetworkTestCapabilityState{State: "not_required"}
}
