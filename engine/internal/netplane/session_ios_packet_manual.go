package netplane

import (
	"context"
	"errors"
	"slices"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// ManualReturn is admitted only by Resume. An ordinary definition preparation
// must not select an older manual grant merely because Handover still exists.
func iosPacketEffectiveCapture(s Session, manualReturn bool) (contracts.NetworkSessionCapture, error) {
	if !manualReturn {
		return s.Capture, nil
	}
	c := s.Handover.ManualCapture
	scope := c.Scope
	if s.Owner.Kind != "manual" || s.Owner.PrincipalID == "" || s.Handover.ManualOwner.Kind != "manual" ||
		s.Handover.ManualOwner.PrincipalID != s.Owner.PrincipalID || s.Capture.Scope.Authority.Kind != "definition" ||
		c.Facts.Platform != "ios" || scope.Requested.Kind != "connection" || scope.Authority.Kind != "manual" ||
		scope.Authority.PrincipalID != s.Owner.PrincipalID || scope.WorkspaceID != s.WorkspaceID ||
		scope.SessionID != s.SessionID || scope.DeviceID != s.DeviceID ||
		scope.DeviceIdentity != s.Capture.Scope.DeviceIdentity || scope.BootIdentity != s.Capture.Scope.BootIdentity ||
		scope.ConnectionGeneration != s.Capture.Scope.ConnectionGeneration || captureHash(scope.IosAgentControl) != captureHash(s.Capture.Scope.IosAgentControl) || c.ScopeHash == "" ||
		captureHash(scope) != c.ScopeHash || c.Grant.ScopeHash != c.ScopeHash ||
		captureHash(c.Grant.Scope) != c.ScopeHash || c.Grant.ApprovedBy != s.Owner.PrincipalID ||
		!slices.Contains(scope.Operations, "attach") || !slices.Contains(scope.Operations, "restore") {
		return c, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	return c, nil
}

// The reusable definition approval remains the request-source grant. Its
// actual platform facts follow the manual producer, whose own approval is
// separately bound by the same capture admission/derivation transaction.
func setIOSPacketEffectiveCapture(s *Session, c contracts.NetworkSessionCapture, manualReturn bool) {
	if !manualReturn {
		s.Capture = c
		return
	}
	s.Handover.ManualCapture = c
	// The bound carrier generation is a Session fact, not a manual-grant fact.
	generation := s.Capture.Facts.ConnectionGeneration
	s.Capture.Facts = c.Facts
	s.Capture.Facts.ConnectionGeneration = generation
	s.Capture.UpdatedAt = c.UpdatedAt
}

func (n *Netplane) iosPacketManualPrincipalGuard(ctx context.Context, s Session) (store.Doc, error) {
	var p authz.Principal
	revision, err := n.DB.Get(ctx, "principal", s.Owner.PrincipalID, &p)
	if err != nil {
		return store.Doc{}, err
	}
	if err = captureAuthorize(p, s.WorkspaceID, "network.manual"); err != nil {
		return store.Doc{}, err
	}
	if p.ExpiresAt != "" {
		expiry, parseErr := time.Parse(time.RFC3339Nano, p.ExpiresAt)
		if parseErr != nil {
			return store.Doc{}, parseErr
		}
		if !time.Now().Before(expiry) {
			return store.Doc{}, errors.New("CREDENTIAL_EXPIRED")
		}
	}
	return store.Doc{Kind: "principal", ID: p.ID, Expected: &revision, ReadOnly: true}, nil
}

func (n *Netplane) iosPacketManualPreviousSourceGuards(ctx context.Context, s Session) ([]store.Doc, error) {
	id := s.Handover.ManualCapture.Facts.NativeCaptureID
	r, revision, err := n.IOSPacketCapture.record(ctx, s.WorkspaceID, id)
	if err != nil {
		return nil, err
	}
	if r.Plan.Owner.NetworkSessionID != s.SessionID || r.Plan.Owner.DeviceID != s.DeviceID ||
		r.Plan.Owner.RouteID != s.RouteID || r.PrincipalID != s.Owner.PrincipalID || r.AttemptID != "" ||
		!r.Closed || r.Pending || r.ObservationPending || r.ProofRef == "" {
		return nil, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	want := iosPacketCaptureResource(r)
	var closed contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, s.WorkspaceID, &closed)
	if err != nil || closed.Kind != want.Kind || closed.OwnerScope != want.OwnerScope || closed.OwnerID != want.OwnerID ||
		closed.DeviceID != want.DeviceID || captureHash(closed.Metadata) != captureHash(want.Metadata) ||
		closed.Status != "closed" || closed.ProofRef != r.ProofRef {
		return nil, errors.Join(err, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED"))
	}
	return []store.Doc{{Kind: "ios_packet_capture", ID: id, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true},
		{Kind: "closure", ID: closed.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}

func (n *Netplane) saveIOSPacketEffectiveCapture(ctx context.Context, expected Session, c contracts.NetworkSessionCapture, r iosPacketCaptureRecord, event string) (Session, error) {
	var guards []store.Doc
	var err error
	if !r.Closed {
		guards, err = n.IOSPacketCapture.guards(ctx, r, false)
		if err != nil {
			return expected, err
		}
	} else {
		want := iosPacketCaptureResource(r)
		var closed contracts.ResourceClosure
		revision, readErr := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, expected.WorkspaceID, &closed)
		if readErr != nil || r.ProofRef == "" || closed.Kind != want.Kind || closed.OwnerScope != want.OwnerScope ||
			closed.OwnerID != want.OwnerID || closed.DeviceID != want.DeviceID ||
			captureHash(closed.Metadata) != captureHash(want.Metadata) || closed.Status != "closed" || closed.ProofRef != r.ProofRef {
			return expected, errors.Join(readErr, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED"))
		}
		guards = append(guards, store.Doc{Kind: "closure", ID: want.ResourceID, Workspace: expected.WorkspaceID, Expected: &revision, ReadOnly: true})
	}
	record, recordRevision, err := n.IOSPacketCapture.record(ctx, expected.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil || captureHash(record) != captureHash(r) {
		return expected, errors.Join(err, store.ErrConflict)
	}
	if r.ManualReturn && r.RootAdmitted && (r.Derivation == nil || r.Derivation.ApprovedScopeHash != c.ScopeHash ||
		r.Derivation.ApprovedGrantHash != captureHash(c.Grant) || r.Derivation.SessionScopeHash != expected.Capture.ScopeHash ||
		r.Derivation.SessionApprovalHash != captureHash(expected.Capture.Grant)) {
		return expected, errors.New("IOS_PACKET_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil || !sameSession(current, expected) {
		return current, errors.Join(err, store.ErrConflict)
	}
	// Source verification captured this same Session revision before its I/O;
	// consume it with the original source/principal/binding and record guards.
	if !r.Closed {
		if guards[0].Kind != "network_session" || guards[0].Expected == nil || *guards[0].Expected != revision {
			return current, store.ErrConflict
		}
		guards = guards[1:]
	}
	c.UpdatedAt = store.Now()
	setIOSPacketEffectiveCapture(&current, c, r.ManualReturn)
	docs := []store.Doc{{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Expected: &revision, Value: current},
		{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: current.WorkspaceID, Expected: &recordRevision, ReadOnly: true}}
	if err = n.DB.Batch(ctx, append(docs, guards...), event, current.SessionID, nil); err == nil {
		if l := n.listeners[current.SessionID]; l != nil {
			l.session = current
		}
	}
	return current, err
}

// Runtime receipts update only the Session still selecting this exact producer.
// Definition approval readiness is independent of its current packet lifecycle.
func (n *Netplane) publishIOSPacketRuntimeFacts(ctx context.Context, r iosPacketCaptureRecord, running bool) error {
	s, err := captureCurrentSession(ctx, n, r.WorkspaceID, r.Plan.Owner.NetworkSessionID)
	if err != nil {
		return err
	}
	if s.State == "ended" || s.Capture.Facts.NativeCaptureID != r.Plan.Owner.CaptureID || sessionPrincipal(s) != r.PrincipalID {
		return nil
	}
	if r.RunID != "" {
		if s.Owner.Kind != "run" || s.Owner.RunID != r.RunID {
			return nil
		}
	} else if s.Owner.Kind != "manual" || s.Owner.PrincipalID != r.PrincipalID {
		return nil
	}
	c, err := iosPacketEffectiveCapture(s, r.ManualReturn)
	if err != nil {
		return err
	}
	approvalState := c.State
	projectIOSPacketCapture(&c, r)
	if c.Scope.Authority.Kind == "definition" {
		c.State = approvalState
	} else if running {
		c.State = "active"
	} else {
		c.State = "closed"
	}
	if running {
		c.Facts.ProxyVerified = true
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "connection"}
	}
	_, err = n.saveIOSPacketEffectiveCapture(ctx, s, c, r, "network.ios_packet_runtime_observed")
	return err
}

func (n *Netplane) restoreManualIOSPacketCapture(ctx context.Context, s Session, owner contracts.NetworkSessionOwner) (Session, error) {
	if n.IOSPacketCapture == nil {
		return s, errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
	}
	if owner != s.Owner {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	manual, err := iosPacketEffectiveCapture(s, true)
	if err != nil {
		return s, err
	}
	if _, err = n.iosPacketManualPrincipalGuard(ctx, s); err != nil {
		return s, err
	}
	var binding contracts.Binding
	if _, err = n.DB.GetInWorkspace(ctx, "binding", s.BindingID, s.WorkspaceID, &binding); err != nil {
		return s, err
	}
	if s.State != "active" || binding.SessionID != s.SessionID || binding.DeviceID != s.DeviceID ||
		binding.OwnerScope != "manual" || binding.OwnerID != s.SessionID || binding.AttemptID != "" ||
		binding.State != "active" || !binding.Ready {
		return s, errors.New("IOS_PACKET_CAPTURE_BINDING_CHANGED")
	}
	service := n.IOSPacketCapture
	var r iosPacketCaptureRecord
	if manual.Facts.NativeCaptureID != "" {
		r, _, err = service.record(ctx, s.WorkspaceID, manual.Facts.NativeCaptureID)
		if err != nil {
			return s, err
		}
		if r.Plan.Owner.NetworkSessionID != s.SessionID || r.Device.DeviceID != s.DeviceID || r.AttemptID != "" {
			return s, errors.New("IOS_PACKET_CAPTURE_SESSION_OWNER_CHANGED")
		}
	}
	// A response lost during this return keeps its exact new producer. An older
	// manual plan was retired before the Run and can never be restarted here.
	if !r.ManualReturn || r.BindingID != binding.BindingID {
		if !r.Closed || r.ProofRef == "" {
			return s, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
		}
		r, err = service.prepare(ctx, s, binding, true, false)
		if err != nil {
			return s, err
		}
	}
	if r.Closed || r.Closing {
		return s, errors.New("IOS_PACKET_CAPTURE_RETIRED")
	}
	if r.Pending || r.ObservationPending {
		r, err = service.status(ctx, r)
		if err != nil {
			return s, err
		}
	}
	if r.Pending || r.ObservationPending || r.ErrorCode != "" {
		return s, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Result.Permission != "granted" {
		if r.LastKind == "consent" || r.Result.Permission == "denied" || r.Result.Permission == "revoked" {
			return s, errors.New("IOS_PACKET_CAPTURE_PERMISSION_UNCONFIRMED")
		}
		r, err = service.mutate(ctx, r, "consent", store.ID("manual_capture_consent"))
		if err != nil {
			return s, err
		}
	}
	r, err = service.awaitConsent(ctx, r)
	if err != nil {
		return s, err
	}
	if r.Pending || r.Result.Permission != "granted" {
		return s, errors.New("IOS_PACKET_CAPTURE_PERMISSION_UNCONFIRMED")
	}
	if r.Result.State != "active" && r.LastKind != "start" {
		r, err = service.mutate(ctx, r, "start", store.ID("manual_capture_start"))
		if err != nil {
			return s, err
		}
	}
	r, err = service.drain(ctx, r)
	if err == nil {
		err = service.running(ctx, r)
	}
	if err != nil {
		return s, err
	}
	current, err := captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
	if err != nil {
		return s, err
	}
	c, err := iosPacketEffectiveCapture(current, r.ManualReturn)
	if err != nil {
		return current, err
	}
	projectIOSPacketCapture(&c, r)
	c.State, c.Facts.ProxyVerified = "active", true
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "connection"}
	return n.saveIOSPacketEffectiveCapture(ctx, current, c, r, "network.ios_packet_manual_returned")
}
