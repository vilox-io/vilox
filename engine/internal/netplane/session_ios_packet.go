package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func isIOSPacketCapture(s Session) bool {
	return s.Capture.Facts.Platform == "ios" && s.Capture.Scope.Requested.Kind == "connection" && !isHostCapture(s)
}

func projectIOSPacketCapture(c *contracts.NetworkSessionCapture, r iosPacketCaptureRecord) {
	result := r.Result
	if iosPacketSourceRetirementComplete(r) {
		result = *r.SourceRetirement.Result
	}
	if c.Facts.NativeCaptureID != r.Plan.Owner.CaptureID {
		c.Facts.TrafficVerified, c.Facts.AppTlsVerified = false, false
		c.Facts.Permission = "unknown"
	}
	c.Facts.NativeCaptureID = r.Plan.Owner.CaptureID
	c.Facts.CarrierID = r.CarrierID
	if result.ProtocolVersion != "" {
		c.Facts.Permission = result.Permission
	}
	c.Facts.SourceStrength = "route-only"
	c.Facts.IosPacketTunnel = result.IosPacketTunnel
	c.Facts.IosPacketTunnelPlan = nil
	c.Facts.IosPacketTunnelPlanHash = ""
	c.Facts.AdmissionProof = result.AdmissionProof
	c.Facts.SystemConsent = result.SystemConsent
	c.Facts.ResourceIDs = []string{iosPacketCaptureResource(r).ResourceID}
	if r.RootAdmitted {
		c.Facts.IosPacketTunnelPlan = r.Plan.IOSPacketTunnelPlan
		c.Facts.IosPacketTunnelPlanHash = r.Plan.PlanHash
		c.Facts.ResourceIDs = append(c.Facts.ResourceIDs, r.Plan.Owner.NetworkSessionID+":ios-packet-configuration")
	}
	if r.CarrierID != "" {
		c.Facts.ResourceIDs = append(c.Facts.ResourceIDs, r.Plan.Owner.CaptureID+":carrier")
	}
	c.Facts.EvidenceRefs = []string{}
	if r.RootAdmitted {
		c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, "native-capture-plan:"+r.Plan.Owner.CaptureID+":"+r.Plan.PlanHash)
	}
	c.Facts.ErrorCode = r.ErrorCode
	c.Facts.ProxyVerified = false
	c.Facts.RestoreVerified = false
	c.Facts.IosPacketTunnelConfigurationRestore = nil
	c.Facts.IosPacketTunnelConfigurationLease = nil
	if result.IosPacketTunnel != nil {
		lease := result.IosPacketTunnel.ConfigurationLease
		c.Facts.IosPacketTunnelConfigurationLease = &lease
	}
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	c.State = "authorization_required"
	if r.Pending || r.ObservationPending {
		c.State = "preparing"
	}
	if r.ErrorCode != "" {
		c.State = "unresolved"
	}
}

func (n *Netplane) authorizeIOSPacketSessionCapture(ctx context.Context, p authz.Principal, s Session, requestID string) (Session, error) {
	if n.IOSPacketCapture == nil || s.Capture.Facts.NativeCaptureID == "" {
		return s, errors.New("IOS_PACKET_CAPTURE_PREPARATION_REQUIRED")
	}
	r, _, err := n.IOSPacketCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return s, err
	}
	if r.Pending || r.ObservationPending {
		return s, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if !r.Closed && r.Result.Permission != "granted" {
		r, err = n.IOSPacketCapture.mutate(ctx, r, "consent", requestID)
		if err != nil {
			return s, err
		}
	}
	// Use the common verification path so a completed configuration review
	// publishes the CA trust observation before projecting Run readiness.
	return n.VerifyCapture(ctx, p, s.WorkspaceID, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
}

func (n *Netplane) verifyIOSPacketSessionCapture(ctx context.Context, p authz.Principal, s Session) (Session, error) {
	if n.IOSPacketCapture == nil || s.Capture.Facts.NativeCaptureID == "" {
		return s, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	service := n.IOSPacketCapture
	r, _, err := service.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return s, err
	}
	if !r.Closed {
		r, err = service.status(ctx, r)
		if err != nil {
			return s, err
		}
	}
	c, err := iosPacketEffectiveCapture(s, r.ManualReturn)
	if err != nil {
		return s, err
	}
	projectIOSPacketCapture(&c, r)
	approved := c.ScopeHash != "" && c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash
	if approved && !r.Pending && !r.ObservationPending && r.ErrorCode == "" && r.Result.Permission == "granted" {
		if c.Scope.Authority.Kind == "definition" {
			if !r.Closed {
				if err = service.Close(ctx, s.WorkspaceID, r.Plan.Owner.CaptureID); err != nil {
					return s, err
				}
				r, _, err = service.record(ctx, s.WorkspaceID, r.Plan.Owner.CaptureID)
				if err != nil {
					return s, err
				}
				latest, readErr := captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
				if readErr != nil || !sameSessionControl(latest, s) || captureHash(latest.Capture.Grant) != captureHash(s.Capture.Grant) {
					return latest, errors.Join(readErr, store.ErrConflict)
				}
				s = latest
				c, err = iosPacketEffectiveCapture(s, r.ManualReturn)
				if err != nil {
					return s, err
				}
				projectIOSPacketCapture(&c, r)
			}
			c.State = "ready"
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
		} else if !r.Closed {
			if r.Result.State == "prepared" && r.LastKind != "start" {
				r, err = service.mutate(ctx, r, "start", store.ID("capture_start"))
				if err != nil {
					return s, err
				}
			}
			if !r.Pending && r.Result.State == "active" {
				r, err = service.drain(ctx, r)
				if err == nil {
					err = service.running(ctx, r)
				}
				if err != nil {
					return s, err
				}
				projectIOSPacketCapture(&c, r)
				c.State = "active"
				c.Facts.ProxyVerified = true
				c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "connection"}
			}
		}
	}
	return n.saveIOSPacketEffectiveCapture(ctx, s, c, r, "network.ios_packet_capture_verified")
}

func (n *Netplane) iosPacketCaptureProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	if s.Capture.Facts.NativeCaptureID == "" {
		return nil, nil
	}
	if n.IOSPacketCapture == nil {
		return nil, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	r, revision, err := n.IOSPacketCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return nil, err
	}
	want := iosPacketCaptureResource(r)
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, s.WorkspaceID, &closure)
	if err != nil || r.Plan.Owner.NetworkSessionID != s.SessionID || r.Device.DeviceID != s.DeviceID ||
		!r.Closed || r.ProofRef == "" || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope ||
		closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || closure.Status != "closed" || closure.ProofRef != r.ProofRef {
		return nil, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	return []store.Doc{
		{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true},
		{Kind: "closure", ID: closure.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true},
	}, nil
}

func (n *Netplane) iosPacketCaptureAdmissionLocked(ctx context.Context, session Session) ([]store.Doc, error) {
	var owner iosPacketCaptureOwner
	revision, err := n.DB.Get(ctx, "ios_packet_capture_owner", session.DeviceID, &owner)
	var docs []store.Doc
	if errors.Is(err, store.ErrNotFound) {
		docs = append(docs, store.Doc{Kind: "ios_packet_capture_owner", ID: session.DeviceID, CreateOnly: true, Value: iosPacketCaptureOwner{DeviceID: session.DeviceID}})
	} else if err != nil {
		return nil, err
	} else {
		if owner.DeviceID != session.DeviceID || owner.CaptureID != "" || owner.WorkspaceID != "" {
			return nil, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
		}
		docs = append(docs, store.Doc{Kind: "ios_packet_capture_owner", ID: session.DeviceID, Expected: &revision, ReadOnly: true})
	}
	proof, err := n.iosPacketCaptureProofLocked(ctx, session)
	return append(docs, proof...), err
}

func (n *Netplane) startIOSPacketAttemptCapture(ctx context.Context, s Session, binding contracts.Binding) error {
	if n.IOSPacketCapture == nil {
		return errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
	}
	if s.Owner.Kind != "run" || s.Owner.RunID != binding.OwnerID || s.Capture.GrantedRunID != binding.OwnerID ||
		s.Capture.Scope.Authority.Kind != "definition" || s.Capture.Scope.Authority.DefinitionHash != s.Owner.DefinitionHash ||
		s.Capture.Grant.ScopeHash != s.Capture.ScopeHash || captureHash(s.Capture.Grant.Scope) != s.Capture.ScopeHash {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	service := n.IOSPacketCapture
	r, _, err := service.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return err
	}
	if r.RunID == "" && r.Closed {
		r, err = service.prepare(ctx, s, binding, false, true)
	}
	if err != nil {
		return err
	}
	if !r.runScoped() || r.RunID != binding.OwnerID || r.Plan.Owner.NetworkSessionID != s.SessionID {
		return errors.New("IOS_PACKET_CAPTURE_RUN_OWNER_CHANGED")
	}
	if r.Result.State == "active" {
		if err = service.running(ctx, r); err != nil {
			return err
		}
		return n.openIOSPacketWindow(ctx, r, binding)
	}
	if r.Pending || r.ObservationPending {
		r, err = service.status(ctx, r)
		if err != nil {
			return err
		}
	}
	if r.Pending || r.ObservationPending || r.Closed || r.Closing || r.ErrorCode != "" {
		return errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Result.Permission != "granted" {
		if r.Result.Permission == "denied" || r.Result.Permission == "revoked" || r.LastKind == "consent" {
			return errors.New("IOS_PACKET_CAPTURE_PERMISSION_UNCONFIRMED")
		}
		r, err = service.mutate(ctx, r, "consent", store.ID("capture_consent"))
		if err != nil {
			return err
		}
	}
	r, err = service.awaitConsent(ctx, r)
	if err != nil {
		return err
	}
	if r.Pending || r.Result.Permission != "granted" {
		return errors.New("IOS_PACKET_CAPTURE_PERMISSION_UNCONFIRMED")
	}
	if r.Result.State != "active" && r.LastKind != "start" {
		r, err = service.mutate(ctx, r, "start", store.ID("capture_start"))
		if err != nil {
			return err
		}
	}
	r, err = service.drain(ctx, r)
	if err != nil {
		return err
	}
	if err = service.running(ctx, r); err != nil {
		return err
	}
	if err = n.publishIOSPacketRuntimeFacts(ctx, r, true); err != nil {
		return err
	}
	return n.openIOSPacketWindow(ctx, r, binding)
}

func (n *Netplane) closeIOSPacketRunCapture(ctx context.Context, workspace, sessionID, runID string) error {
	s, err := captureCurrentSession(ctx, n, workspace, sessionID)
	if err != nil || !isIOSPacketCapture(s) || s.Capture.Facts.NativeCaptureID == "" {
		return err
	}
	if n.IOSPacketCapture == nil {
		return errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	r, _, err := n.IOSPacketCapture.record(ctx, workspace, s.Capture.Facts.NativeCaptureID)
	if err != nil || !r.runScoped() {
		return err
	}
	if s.Owner.Kind != "run" || s.Owner.RunID != runID || r.RunID != runID || r.Plan.Owner.NetworkSessionID != sessionID {
		return errors.New("IOS_PACKET_CAPTURE_RUN_OWNER_CHANGED")
	}
	return n.IOSPacketCapture.Close(ctx, workspace, r.Plan.Owner.CaptureID)
}

func (n *Netplane) detachIOSPacketAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) error {
	if n.IOSPacketCapture == nil {
		return errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
	}
	r, err := n.IOSPacketCapture.attemptRecord(ctx, workspace, endpoint.BindingID, endpoint.AttemptID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // No capture was admitted for this endpoint.
	}
	if err != nil {
		return err
	}
	if r.EndpointID != endpoint.EndpointID || r.RunID != endpoint.RunID || r.Plan.Owner.NetworkSessionID != endpoint.SessionID {
		return errors.New("IOS_PACKET_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return n.IOSPacketCapture.Close(ctx, workspace, r.Plan.Owner.CaptureID)
}

func (n *Netplane) closeIOSPacketSessionCapture(ctx context.Context, workspace, sessionID string, shutdown bool) error {
	s, err := captureCurrentSession(ctx, n, workspace, sessionID)
	if err != nil {
		return err
	}
	if !isIOSPacketCapture(s) {
		if !shutdown && s.Owner.RunID != "" {
			return nil
		} // The common borrowed-session gate closes no subordinate.
		if n.IOSPacketCapture == nil || n.IOSPacketCapture.config.CloseControl == nil {
			return nil
		}
		return n.IOSPacketCapture.config.CloseControl(ctx, workspace, sessionID)
	}
	if !shutdown && s.Owner.RunID != "" {
		return errors.New("SESSION_BORROWED")
	}
	if n.IOSPacketCapture == nil {
		return errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	if s.Capture.Facts.NativeCaptureID != "" {
		if err := n.IOSPacketCapture.Close(ctx, workspace, s.Capture.Facts.NativeCaptureID); err != nil {
			return err
		}
	}
	if err = n.IOSPacketCapture.RestoreSession(ctx, workspace, sessionID); err != nil {
		return err
	}
	if n.IOSPacketCapture.config.CloseControl == nil {
		return errors.New("IOS_AGENT_CONTROL_CLOSURE_UNAVAILABLE")
	}
	return n.IOSPacketCapture.config.CloseControl(ctx, workspace, sessionID)
}

func (n *Netplane) iosPacketSessionClosureFacts(ctx context.Context, s Session, c contracts.NetworkSessionCapture) (contracts.NetworkSessionCapture, error) {
	if n.IOSPacketCapture == nil {
		return c, errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
	}
	if _, err := n.iosPacketCaptureProofLocked(ctx, s); err != nil {
		return c, err
	}
	if c.Facts.NativeCaptureID != "" {
		r, _, err := n.IOSPacketCapture.record(ctx, s.WorkspaceID, c.Facts.NativeCaptureID)
		if err != nil {
			return c, err
		}
		// Preserve the original capture's terminal receipt. Configuration
		// restoration below is a separate operation with its own observations.
		projectIOSPacketCapture(&c, r)
		c.State = "closed"
		c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
	}
	lease, _, err := n.IOSPacketCapture.leaseRecord(ctx, s.WorkspaceID, s.SessionID)
	if errors.Is(err, store.ErrNotFound) {
		if c.Facts.NativeCaptureID == "" {
			return c, nil
		}
		r, _, loadErr := n.IOSPacketCapture.record(ctx, s.WorkspaceID, c.Facts.NativeCaptureID)
		if loadErr != nil {
			return c, loadErr
		}
		// A closed preflight that never admitted Native Prepare acquired no
		// configuration lease. Its capture proof is not a restoration receipt.
		if r.Closed && !r.RootAdmitted && r.LastRequestID == "" &&
			r.Plan.Owner.NetworkSessionID == s.SessionID && r.Device.DeviceID == s.DeviceID {
			c.Facts.IosPacketTunnelConfigurationLease = nil
			c.Facts.IosPacketTunnelConfigurationRestore = nil
			c.Facts.RestoreVerified, c.Facts.ProxyVerified = false, false
			c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
			return c, nil
		}
	}
	if err != nil {
		return c, err
	}
	if !lease.Closed || lease.RestoreResult == nil {
		return c, errors.New("IOS_PACKET_CONFIGURATION_RESTORE_UNCONFIRMED")
	}
	if err = n.IOSPacketCapture.verifyRestoredLease(ctx, lease); err != nil {
		return c, err
	}
	c.Facts.IosPacketTunnelConfigurationRestore = lease.RestoreResult
	c.Facts.IosPacketTunnelConfigurationLease = lease.RestoreResult.ConfigurationLease
	c.Facts.RestoreVerified = lease.RestoreResult.ConfigurationRestored
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	c.Facts.ProxyVerified = false
	c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, lease.ProofRef)
	return c, nil
}
