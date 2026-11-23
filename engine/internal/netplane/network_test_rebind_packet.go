package netplane

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// verifyingRebindSession reads the Session a rebind step may move: the same
// owner that BeginNetworkTestRebind accepted, still recorded as verifying.
func (n *Netplane) verifyingRebindSession(ctx context.Context, workspace, sessionID string) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	if !rebindOwner(s) || s.Capture.Facts.RebindState != "verifying" {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return s, nil
}

// ReplaceRebindListener moves the verifying Session's own listener to the
// address pair selected on the current carrier. It runs only when no attempt
// endpoint, attempt binding or capture carrier of this Session is live, so no
// dispatched input is in flight. The new socket is bound first; the new
// Address/SourceAddress are published in one CAS on the exact Session; only
// then is the same sessionID served from the new socket and the old one
// stopped. Owner, scope, scope hash, grant, binding and rules are unchanged.
// Any failure before publication leaves the old listener and the Session in
// rebinding untouched.
func (n *Netplane) ReplaceRebindListener(ctx context.Context, workspace, sessionID, address, source string) (Session, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsMulticast() || net.ParseIP(source) == nil {
		return Session{}, errors.New("NETWORK_ROUTE_INTERFACE_FACTS_INVALID")
	}
	s, err := n.verifyingRebindSession(ctx, workspace, sessionID)
	if err != nil {
		return s, err
	}
	ln, err := listenHost(ctx, address, nil)
	if err != nil {
		return s, fmt.Errorf("configured endpoint unavailable; no alternate endpoint selected: %w", err)
	}
	next := s
	next.Address, next.SourceAddress = ln.Addr().String(), source
	n.mu.Lock()
	fail := func(cause error) (Session, error) {
		n.mu.Unlock()
		_ = ln.Close()
		return s, cause
	}
	if n.shuttingDown {
		return fail(errors.New("NETWORK_STOPPING"))
	}
	l := n.listeners[sessionID]
	// The persisted Session is authoritative for capture facts; the listener
	// must still serve exactly this owner, binding and old address.
	if !listenerLive(l) || l.captureRestoring || len(l.endpoints) != 0 || l.session.SessionID != s.SessionID ||
		l.session.WorkspaceID != s.WorkspaceID || l.session.DeviceID != s.DeviceID || l.session.Owner != s.Owner ||
		l.session.BindingID != s.BindingID || l.session.Address != s.Address || l.sourceAddress != s.SourceAddress {
		return fail(errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED"))
	}
	if s.Owner.Kind == "run" && l.current != nil ||
		s.Owner.Kind == "manual" && (l.current == nil || l.current.Info.BindingID != s.BindingID || l.current.Info.OwnerScope != "manual") {
		return fail(errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED"))
	}
	for _, carrier := range n.carriers {
		if carrier.info.Owner.NetworkSessionID == sessionID && carrier.net != nil {
			return fail(errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED"))
		}
	}
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &current)
	if err != nil {
		return fail(err)
	}
	if !sameSession(current, s) {
		return fail(store.ErrConflict)
	}
	if err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: sessionID, Workspace: workspace, Value: next, Expected: &revision}}, "network.test_session_listener_replaced", sessionID, nil); err != nil {
		return fail(err)
	}
	oldNet, oldServer, oldDone := l.net, l.server, l.serveDone
	l.net, l.sourceAddress, l.session, l.serveDone = ln, source, next, make(chan struct{})
	l.server = n.sessionServer(l)
	server, done := l.server, l.serveDone
	n.mu.Unlock()
	go func() {
		defer close(done)
		_ = server.Serve(&boundListener{Listener: ln, n: n, l: l})
	}()
	var stopErr error
	if e := oldNet.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
		stopErr = errors.Join(stopErr, e)
	}
	if e := oldServer.Close(); e != nil && !errors.Is(e, net.ErrClosed) && !errors.Is(e, http.ErrServerClosed) {
		stopErr = errors.Join(stopErr, e)
	}
	select {
	case <-oldDone:
	case <-ctx.Done():
		stopErr = errors.Join(stopErr, errors.New("NETWORK_LISTENER_STOP_UNCONFIRMED"))
	}
	return next, stopErr
}

// RetireRebindIOSPacketCapture closes the PacketTunnel capture and its packet
// carrier that were bound to the lost address pair. The persistent VPN
// configuration lease and Agent control are not touched. A borrowed Session is
// between attempts, so its attempt capture must already be closed.
func (n *Netplane) RetireRebindIOSPacketCapture(ctx context.Context, workspace, sessionID string) error {
	s, err := n.verifyingRebindSession(ctx, workspace, sessionID)
	if err != nil {
		return err
	}
	id := s.Capture.Facts.NativeCaptureID
	if id == "" {
		return nil
	}
	if n.IOSPacketCapture == nil {
		return errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
	}
	r, _, err := n.IOSPacketCapture.record(ctx, workspace, id)
	if err != nil {
		return err
	}
	if r.Plan.Owner.NetworkSessionID != sessionID || r.Device.DeviceID != s.DeviceID {
		return errors.New("IOS_PACKET_CAPTURE_SESSION_OWNER_CHANGED")
	}
	if s.Owner.Kind == "run" {
		if !r.Closed {
			return errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
		}
		return nil
	}
	return n.IOSPacketCapture.Close(ctx, workspace, id)
}

// VerifyRebindIOSPacketCapture builds a new PacketTunnel plan and carrier on
// the route just prepared for the new address (when the Session owned one),
// then runs the original manual verification. A capture that was active
// before the carrier switch must be active again; otherwise the Session stays
// in rebinding.
func (n *Netplane) VerifyRebindIOSPacketCapture(ctx context.Context, p authz.Principal, workspace, sessionID string, requireActive bool) (Session, error) {
	s, err := n.verifyingRebindSession(ctx, workspace, sessionID)
	if err != nil {
		return s, err
	}
	if s.Owner.Kind != "manual" {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if isIOSPacketCapture(s) && s.Capture.Facts.NativeCaptureID != "" {
		if n.IOSPacketCapture == nil {
			return s, errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
		}
		var binding contracts.Binding
		if _, err = n.DB.GetInWorkspace(ctx, "binding", s.BindingID, workspace, &binding); err != nil {
			return s, err
		}
		if binding.SessionID != s.SessionID || binding.OwnerScope != "manual" || binding.AttemptID != "" {
			return s, errors.New("IOS_PACKET_CAPTURE_BINDING_CHANGED")
		}
		if _, err = n.IOSPacketCapture.Prepare(ctx, s, binding); err != nil {
			return s, err
		}
	}
	if s, err = n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: sessionID}); err != nil {
		return s, err
	}
	if requireActive && s.Capture.State != "active" {
		return s, errors.New("IOS_PACKET_CAPTURE_PERMISSION_UNCONFIRMED")
	}
	return s, nil
}
