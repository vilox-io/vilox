package netplane

import (
	"context"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// boundConnectionGeneration is the carrier generation the Session currently
// serves. The frozen scope keeps the bind-time generation (so scope hash and
// grant never change on a carrier switch); a completed rebind records the new
// generation as a fact. Every carrier guard compares against this value.
func boundConnectionGeneration(s Session) string {
	if g := s.Capture.Facts.ConnectionGeneration; g != "" {
		return g
	}
	return s.Capture.Scope.ConnectionGeneration
}

// BoundConnectionGeneration exposes the same carrier guard to the API
// projection so readiness and admission never compare different generations.
func BoundConnectionGeneration(s Session) string { return boundConnectionGeneration(s) }

// runRebindOwner is the exact borrowed identity a Run-owned rebind must keep:
// the Session is paused between attempts under the Run that the handover
// recorded, and its grant is the frozen definition grant for that Run. Rebind
// never changes any of these fields.
func runRebindOwner(s Session) bool {
	o := s.Owner
	return s.State == "paused" && o.Kind == "run" && o.RunID != "" && o.PrincipalID == "" && o.DefinitionHash != "" &&
		s.Handover.RunOwner == o && s.Handover.ManualOwner.Kind == "manual" && s.Handover.ManualOwner.PrincipalID != "" &&
		s.Handover.SnapshotID != "" && s.Capture.GrantedRunID == o.RunID &&
		s.Capture.Scope.Authority.Kind == "definition" && s.Capture.Scope.Authority.DefinitionHash == o.DefinitionHash
}

// RunRebindOwner reports whether a Session is borrowed by exactly the Run its
// handover recorded, so callers can route the rebind through the Run path.
func RunRebindOwner(s Session) bool { return runRebindOwner(s) }

// rebindRunOwner proves the borrowing Run is still the live owner of exactly
// this Session on this device. Its revision guards the rebind commit.
func (n *Netplane) rebindRunOwner(ctx context.Context, s Session) (int64, error) {
	var run contracts.Run
	revision, err := n.DB.GetInWorkspace(ctx, "run", s.Owner.RunID, s.WorkspaceID, &run)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return 0, errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
		return 0, err
	}
	if run.RunID != s.Owner.RunID || run.WorkspaceID != s.WorkspaceID || run.DefinitionHash != s.Owner.DefinitionHash ||
		run.Lifecycle != "queued" && run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested ||
		slices.Contains(run.CancelledDeviceIDs, s.DeviceID) || run.NetworkSessions[s.DeviceID] != s.SessionID {
		return 0, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return revision, nil
}

// rebindOwner accepts only the two owners that may move their own carrier:
// an active manual Session, or a borrowed Session under its exact Run owner.
func rebindOwner(s Session) bool {
	if s.Owner.Kind == "run" {
		return runRebindOwner(s)
	}
	return s.State == "active" && s.Owner.Kind == "manual" && s.Owner.RunID == ""
}

// sessionRouteOwner is the one rule for who may claim the Session-level
// route: an active manual Session, or a borrowed Session that is between
// attempts and has recorded a verifying rebind under its exact Run owner.
// Called under n.mu. Attempt-owned routes keep their own claim path.
func sessionRouteOwner(s Session, l *listener) bool {
	if s.State == "active" && s.Owner.Kind == "manual" && s.Owner.RunID == "" {
		return true
	}
	return runRebindOwner(s) && s.Capture.Facts.RebindState == "verifying" &&
		l != nil && len(l.endpoints) == 0 && l.current == nil
}

// VerifyRunRebind is the verification of a borrowed Session's new carrier.
// Between attempts Borrow has suspended the source, so the attempt-time
// capture state and source guards are not consulted. The proof is explicit:
// exact live Run owner and handover, unchanged scope/scope hash/grant, the
// same device identity and boot on the recorded bound generation, the
// Session-level route just prepared on that generation, and a live listener
// with no attempt endpoint or binding. No input is dispatched.
func (n *Netplane) VerifyRunRebind(ctx context.Context, workspace, sessionID string) error {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return err
	}
	if !runRebindOwner(s) || s.Capture.Facts.RebindState != "verifying" {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if _, err := n.rebindRunOwner(ctx, s); err != nil {
		return err
	}
	c := s.Capture
	if c.ScopeHash == "" || c.ScopeHash != captureHash(c.Scope) || c.Grant.ScopeHash != c.ScopeHash ||
		captureHash(c.Grant.Scope) != c.ScopeHash || c.Scope.WorkspaceID != s.WorkspaceID ||
		c.Scope.SessionID != s.SessionID || c.Scope.DeviceID != s.DeviceID {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return err
	}
	if d.DeviceID != s.DeviceID || d.Presence.Status != "present" || d.Control.Status != "connected" ||
		c.Scope.DeviceIdentity != "" && d.PlatformIdentityRef != c.Scope.DeviceIdentity ||
		c.Scope.BootIdentity != "" && d.BootIdentity != c.Scope.BootIdentity ||
		d.ConnectionGeneration == "" || d.ConnectionGeneration != boundConnectionGeneration(s) {
		return errors.New("NETWORK_TEST_SESSION_REBIND_CHANGED")
	}
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	if s.RouteID == "" {
		return errors.New("PROXY_ROUTE_NOT_READY")
	}
	route, err := n.Routes.GetReady(ctx, workspace, s.RouteID, s.DeviceID)
	if err != nil {
		return err
	}
	if route.SessionID != s.SessionID || route.EndpointID != "" || route.CarrierID != "" || route.HostAddress != s.Address ||
		route.PlatformIdentityRef != d.PlatformIdentityRef || route.BootIdentity != d.BootIdentity ||
		route.ConnectionGeneration != d.ConnectionGeneration {
		return errors.New("PROXY_ROUTE_NOT_READY")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !listenerLive(l) || len(l.endpoints) != 0 || l.current != nil || !sameSession(l.session, s) {
		return errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
	}
	return nil
}

// commitRebind is the only writer of rebind facts. A Run-owned Session is
// rebound only between attempts: no attempt endpoint or binding may be live,
// so no dispatched input is in flight and nothing is replayed. The borrowing
// Run record is a read guard of the same transaction.
func (n *Netplane) commitRebind(ctx context.Context, expected, next Session, event string) (Session, error) {
	docs := []store.Doc{}
	if expected.Owner.Kind == "run" {
		runRevision, err := n.rebindRunOwner(ctx, expected)
		if err != nil {
			return expected, err
		}
		docs = append(docs, store.Doc{Kind: "run", ID: expected.Owner.RunID, Workspace: expected.WorkspaceID, Expected: &runRevision, ReadOnly: true})
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil {
		return current, err
	}
	if captureHash(current) != captureHash(expected) {
		return current, store.ErrConflict
	}
	l := n.listeners[expected.SessionID]
	if expected.Owner.Kind == "run" && (!listenerLive(l) || len(l.endpoints) != 0 || l.current != nil) {
		return current, errors.New("NETWORK_PREVIOUS_ATTEMPT_NOT_CLOSED")
	}
	docs = append(docs, store.Doc{Kind: "network_session", ID: next.SessionID, Workspace: next.WorkspaceID, Value: next, Expected: &revision})
	if err = n.DB.Batch(ctx, docs, event, next.SessionID, nil); err != nil {
		return current, err
	}
	if l != nil {
		l.session = next
	}
	return next, nil
}

// BeginNetworkTestRebind is the only entry from rebinding: it accepts the same
// device identity and boot on a new carrier generation, records that
// generation as verifying and returns the current device. Owner, handover,
// scope, scope hash and grant are unchanged; a borrowed Session stays borrowed
// by the same Run. Input stays paused (lifecycle remains rebinding, and no new
// attempt endpoint is admitted) until FinishNetworkTestRebind.
func (n *Netplane) BeginNetworkTestRebind(ctx context.Context, workspace, sessionID, expectedGeneration string) (Session, contracts.Device, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, contracts.Device{}, err
	}
	if s.Generation != expectedGeneration {
		return s, contracts.Device{}, store.ErrConflict
	}
	if !rebindOwner(s) {
		return s, contracts.Device{}, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	lifecycle, d, found, err := n.NetworkTestLifecycle(ctx, s)
	if err != nil {
		return s, d, err
	}
	if lifecycle.State != "rebinding" || !found || d.ConnectionGeneration == "" {
		return s, d, errors.New("NETWORK_TEST_SESSION_NOT_REBINDING")
	}
	next := s
	next.Capture.Facts.ConnectionGeneration = d.ConnectionGeneration
	next.Capture.Facts.RebindState = "verifying"
	next.Capture.Facts.RebindErrorCode = ""
	next.Capture.UpdatedAt = store.Now()
	saved, err := n.commitRebind(ctx, s, next, "network.test_session_rebinding")
	return saved, d, err
}

// FinishNetworkTestRebind clears verifying only for the exact generation that
// was recorded, under the same owner, after the caller re-established the
// route on the current carrier and verified it. The current device must still
// be the expected device and the frozen identity and boot; a change after
// Begin leaves verifying in place (the lifecycle then computes cut_pending).
func (n *Netplane) FinishNetworkTestRebind(ctx context.Context, workspace, sessionID string, expected contracts.Device) (Session, error) {
	generation := expected.ConnectionGeneration
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	if !rebindOwner(s) {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if err := rebindDeviceUnchanged(s, expected, d); err != nil {
		return s, err
	}
	if s.Capture.Facts.RebindState != "verifying" || s.Capture.Facts.ConnectionGeneration != generation ||
		generation == "" || d.ConnectionGeneration != generation || d.Presence.Status != "present" ||
		d.Control.Status != "connected" || !n.transportLive(s.SessionID) {
		return s, errors.New("NETWORK_TEST_SESSION_REBIND_CHANGED")
	}
	next := s
	next.Capture.Facts.RebindState = ""
	next.Capture.Facts.RebindErrorCode = ""
	next.Capture.UpdatedAt = store.Now()
	return n.commitRebind(ctx, s, next, "network.test_session_rebound")
}

// rebindDeviceUnchanged is the identity/boot guard of every rebind step: the
// current device is the device Begin returned and still matches the frozen
// scope. Its codes are the lifecycle's cut_pending codes.
func rebindDeviceUnchanged(s Session, expected, current contracts.Device) error {
	scope := s.Capture.Scope
	if current.DeviceID != s.DeviceID || expected.DeviceID != s.DeviceID || current.PlatformIdentityRef != expected.PlatformIdentityRef ||
		scope.DeviceIdentity != "" && current.PlatformIdentityRef != scope.DeviceIdentity {
		return errors.New("DEVICE_IDENTITY_CHANGED")
	}
	if current.BootIdentity != expected.BootIdentity || scope.BootIdentity != "" && current.BootIdentity != scope.BootIdentity {
		return errors.New("DEVICE_BOOT_CHANGED")
	}
	return nil
}

// RecordNetworkTestRebindFailure keeps the exact code of a failed rebind on
// the verifying Session of the same owner principal. It never clears
// verifying, never changes owner, scope or grant and admits no input. When the
// Session was not moved to verifying, only the event is recorded.
func (n *Netplane) RecordNetworkTestRebindFailure(ctx context.Context, workspace, sessionID, principalID string, cause error) error {
	if cause == nil {
		return nil
	}
	code := firstCode(cause, "NETWORK_TEST_SESSION_REBIND_FAILED")
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if principalID == "" || sessionPrincipal(s) != principalID {
		return nil
	}
	if !rebindOwner(s) || s.Capture.Facts.RebindState != "verifying" {
		return n.DB.Append(ctx, workspace, "network.test_session_rebind_failed", sessionID, map[string]any{"code": code})
	}
	if s.Capture.Facts.RebindErrorCode == code {
		return nil
	}
	next := s
	next.Capture.Facts.RebindErrorCode = code
	next.Capture.UpdatedAt = store.Now()
	_, err := n.commitRebind(ctx, s, next, "network.test_session_rebind_failed")
	return err
}
