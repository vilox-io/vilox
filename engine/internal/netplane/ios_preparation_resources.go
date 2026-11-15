package netplane

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	"dev.vilox/engine/internal/store"
)

func (s *IOSPreparationService) claim(ctx context.Context, r iospreparation.Record) error {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	if e := s.n.DB.DispatchError(); e != nil {
		return e
	}
	b := r.Plan.Binding
	_, _, docs, e := s.liveBindingLocked(ctx, b.WorkspaceID, b.SessionID, b.AppID, &b)
	if e != nil {
		return e
	}
	d, revision, e := s.document(ctx, b.WorkspaceID, r.Plan.ID)
	if e != nil {
		return e
	}
	if d.Claimed || d.Record.State != "planned" || d.Record.Plan.Hash != r.Plan.Hash || d.Record.Plan.Binding != b {
		return errors.New("IOS_PREPARATION_CLAIM_OWNER_CHANGED")
	}
	d.Claimed = true
	resource := iosPreparationResource(r)
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		leaseID := digest.Hash([]byte(b.PlatformIdentity))
		var lease struct {
			PlanID string `json:"planId"`
		}
		_, leaseErr := s.n.DB.Get(ctx, "ios_physical_proxy_lease", leaseID, &lease)
		if leaseErr == nil {
			return errors.New("IOS_PHYSICAL_PROXY_CONFIGURATION_LEASE_OCCUPIED")
		}
		if !errors.Is(leaseErr, store.ErrNotFound) {
			return leaseErr
		}
		docs = append(docs, store.Doc{Kind: "ios_physical_proxy_lease", ID: leaseID, Workspace: b.WorkspaceID, Value: map[string]string{"planId": r.Plan.ID, "planHash": r.Plan.Hash, "sessionId": b.SessionID, "deviceId": b.DeviceID, "platformIdentity": b.PlatformIdentity}, CreateOnly: true})
	}
	docs = append(docs, store.Doc{Kind: "ios_capture_preparation", ID: r.Plan.ID, Workspace: b.WorkspaceID, Value: d, Expected: &revision}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: b.WorkspaceID, Value: resource, CreateOnly: true})
	return s.n.DB.Batch(ctx, docs, "network.ios_preparation_claimed", r.Plan.ID, nil)
}

func iosPreparationResource(r iospreparation.Record) contracts.ResourceClosure {
	b := r.Plan.Binding
	return contracts.ResourceClosure{ResourceID: preparationResourceID(r.Plan.ID), Kind: "ios_proxy_configuration", OwnerScope: "manual", OwnerID: b.SessionID, DeviceID: b.DeviceID, Critical: true, RequiredForVerdict: false, Status: "pending", Metadata: map[string]any{"planId": r.Plan.ID, "planHash": r.Plan.Hash, "bindingHash": iospreparation.BindingHash(b), "engineInstance": b.EngineInstance, "listenerId": b.ListenerID, "routeId": b.RouteID, "sessionId": b.SessionID, "scope": r.Plan.Scope}}
}

func resourceOwnsIOSPreparation(c contracts.ResourceClosure, r iospreparation.Record) bool {
	wanted := iosPreparationResource(r)
	if c.ResourceID != wanted.ResourceID || c.Kind != wanted.Kind || c.OwnerScope != wanted.OwnerScope || c.OwnerID != wanted.OwnerID || c.DeviceID != wanted.DeviceID || !c.Critical {
		return false
	}
	for k, v := range wanted.Metadata {
		if c.Metadata[k] != v {
			return false
		}
	}
	return true
}

// Cleanup checks the original owner, not a current live Device/CA or new Engine
// PID. The Mac can and must be restored after the phone/session disappeared.
func (s *IOSPreparationService) cleanupDocumentsLocked(ctx context.Context, r iospreparation.Record) (iosPreparationDocument, int64, contracts.ResourceClosure, int64, error) {
	b := r.Plan.Binding
	d, revision, e := s.document(ctx, b.WorkspaceID, r.Plan.ID)
	if e != nil {
		return d, revision, contracts.ResourceClosure{}, 0, e
	}
	if d.Record.Plan.Hash != r.Plan.Hash || d.Record.Plan.Binding != b {
		return d, revision, contracts.ResourceClosure{}, 0, errors.New("IOS_PREPARATION_CLEANUP_OWNER_CHANGED")
	}
	var session Session
	if _, e = s.n.DB.GetInWorkspace(ctx, "network_session", b.SessionID, b.WorkspaceID, &session); e != nil || session.SessionID != b.SessionID || session.WorkspaceID != b.WorkspaceID || session.DeviceID != b.DeviceID {
		return d, revision, contracts.ResourceClosure{}, 0, preparationError("IOS_PREPARATION_ORIGINAL_SESSION_CHANGED", e)
	}
	var route contracts.ProxyRoute
	if _, e = s.n.DB.GetInWorkspace(ctx, "proxy_route", b.RouteID, b.WorkspaceID, &route); e != nil || route.RouteID != b.RouteID || route.WorkspaceID != b.WorkspaceID || route.Platform != "ios" || route.Kind != "direct" || route.RuntimeKind != b.RuntimeKind || route.EndpointID != "" || route.SessionID != b.SessionID || route.DeviceID != b.DeviceID || route.StudioInstance != b.EngineInstance || route.HostAddress != b.HostAddress || route.ProxyAddress != b.ProxyAddress || route.PlatformIdentityRef != b.PlatformIdentity || route.DebugTarget != b.DebugTarget || route.BootIdentity != b.BootIdentity || route.ConnectionGeneration != b.ConnectionGeneration {
		return d, revision, contracts.ResourceClosure{}, 0, preparationError("IOS_PREPARATION_ORIGINAL_ROUTE_CHANGED", e)
	}
	if !d.Claimed {
		return d, revision, contracts.ResourceClosure{}, 0, nil
	}
	var resource contracts.ResourceClosure
	cr, e := s.n.DB.GetInWorkspace(ctx, "closure", preparationResourceID(r.Plan.ID), b.WorkspaceID, &resource)
	if e != nil || !resourceOwnsIOSPreparation(resource, r) {
		return d, revision, resource, cr, preparationError("IOS_PREPARATION_RESOURCE_OWNER_CHANGED", e)
	}
	return d, revision, resource, cr, nil
}

func (s *IOSPreparationService) validateCleanup(ctx context.Context, r iospreparation.Record) error {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	_, _, _, _, e := s.cleanupDocumentsLocked(ctx, r)
	return e
}

func (s *IOSPreparationService) publish(ctx context.Context, r iospreparation.Record) error {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	d, revision, resource, cr, e := s.cleanupDocumentsLocked(ctx, r)
	if e != nil {
		return e
	}
	if r.TrustVerified || r.AppTLSVerified {
		return errors.New("IOS_PREPARATION_ACCEPTANCE_PROOF_NOT_IMPLEMENTED")
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope && r.State == "closed" && resource.Status == "closed" && resource.ProofRef != "" {
		// A closed historical owner must not inspect or remove a replacement
		// configuration lease acquired later by another NetworkSession.
		return nil
	}
	previous := d.Record
	d.Record = r
	docs := []store.Doc{{Kind: "ios_capture_preparation", ID: r.Plan.ID, Workspace: r.Plan.Binding.WorkspaceID, Value: d, Expected: &revision}}
	if d.Claimed {
		previousClosureClosed := resource.Status == "closed" && resource.ProofRef != ""
		resource.Status = "pending"
		resource.Reason = ""
		resource.ProofRef = ""
		switch r.State {
		case "closed":
			physicalRestored := r.Plan.Scope == iospreparation.PhysicalSettingsScope && r.Plan.Physical != nil && r.PhysicalPhase != nil && r.PhysicalPhase.Result != nil && r.PhysicalPhase.Result.State == "completed" && r.PhysicalPhase.Result.ProofRef != "" && iospreparation.PhysicalSnapshotMatches(r.PhysicalReadback, r.Plan.Physical.Original)
			if r.RestoreVerified && (r.Readback != nil || physicalRestored) {
				resource.Status = "closed"
				resource.ProofRef = iosReceiptProof("restored", r)
			} else if previous.State == "rejected" || previous.State == "planned" && r.Operation == "" {
				resource.Status = "closed"
				resource.ProofRef = iosReceiptProof("not-dispatched", r)
			} else if previous.State == "closed" && !previous.RestoreVerified {
				var closed contracts.ResourceClosure
				if _, e := s.n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, r.Plan.Binding.WorkspaceID, &closed); e != nil || closed.Status != "closed" || closed.ProofRef == "" {
					return errors.New("IOS_PREPARATION_PREVIOUS_CLOSURE_UNCONFIRMED")
				}
				resource.Status = "closed"
				resource.ProofRef = closed.ProofRef
			} else {
				return errors.New("IOS_PREPARATION_RESTORE_PROOF_REQUIRED")
			}
		case "rejected":
			resource.Status = "closed"
			resource.ProofRef = iosReceiptProof("not-dispatched", r)
		case "unresolved", "restoring", "restore_rejected":
			resource.Status = "unresolved"
			resource.Reason = r.ErrorCode
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.Plan.Binding.WorkspaceID, Value: resource, Expected: &cr})
		if r.Plan.Scope == iospreparation.PhysicalSettingsScope && resource.Status == "closed" {
			leaseID := digest.Hash([]byte(r.Plan.Binding.PlatformIdentity))
			var lease struct {
				PlanID    string `json:"planId"`
				PlanHash  string `json:"planHash"`
				SessionID string `json:"sessionId"`
			}
			leaseRevision, leaseErr := s.n.DB.Get(ctx, "ios_physical_proxy_lease", leaseID, &lease)
			if leaseErr == nil {
				if lease.PlanID != r.Plan.ID || lease.PlanHash != r.Plan.Hash || lease.SessionID != r.Plan.Binding.SessionID {
					return errors.New("IOS_PHYSICAL_PROXY_CONFIGURATION_LEASE_CHANGED")
				}
				docs = append(docs, store.Doc{Kind: "ios_physical_proxy_lease", ID: leaseID, Workspace: r.Plan.Binding.WorkspaceID, Delete: true, Expected: &leaseRevision})
			} else if !errors.Is(leaseErr, store.ErrNotFound) {
				return leaseErr
			} else if !previousClosureClosed {
				return errors.New("IOS_PHYSICAL_PROXY_CONFIGURATION_LEASE_REQUIRED")
			}
		}
	}
	return s.n.DB.Batch(ctx, docs, "network.ios_preparation_updated", r.Plan.ID, map[string]any{"state": r.State, "restoreVerified": r.RestoreVerified})
}

func (n *Netplane) abortIOSPreparationClose(l *listener, completion *sessionClose, err error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if l != nil && l.closeResult == completion {
		l.captureRestoring = false
		l.closing = false
		l.retiring = false
		completion.err = err
		close(completion.done)
	}
	return err
}

func iosReceiptProof(kind string, r iospreparation.Record) string {
	b, _ := json.Marshal(r)
	return "ios-proxy-" + kind + ":" + r.Plan.ID + ":" + digest.Hash(b)
}

func (n *Netplane) iosPreparationDocuments(ctx context.Context, workspace, sessionID string) ([]iosPreparationDocument, error) {
	rows, e := n.DB.List(ctx, "ios_capture_preparation", workspace)
	if e != nil {
		return nil, e
	}
	result := []iosPreparationDocument{}
	for _, raw := range rows {
		var d iosPreparationDocument
		if e := contracts.DecodeJSON(raw, &d); e != nil {
			return nil, e
		}
		if d.Record.Plan.Binding.WorkspaceID == workspace && d.Record.Plan.Binding.SessionID == sessionID {
			result = append(result, d)
		}
	}
	return result, nil
}

// Called under n.mu at session admission. Closed history never blocks a
// neighbor, but a missing/unconfirmed resource cannot be treated as retired.
func (n *Netplane) iosPreparationAdmissionLocked(ctx context.Context, workspace, sessionID string) error {
	pending, e := n.iosPreparationCleanupPending(ctx, workspace, sessionID)
	if e != nil {
		return e
	}
	if pending {
		return errors.New("IOS_PREPARATION_CLEANUP_REQUIRED")
	}
	return nil
}

func (n *Netplane) iosPreparationCleanupPending(ctx context.Context, workspace, sessionID string) (bool, error) {
	rows, e := n.iosPreparationDocuments(ctx, workspace, sessionID)
	if e != nil {
		return false, e
	}
	for _, d := range rows {
		if d.Record.Plan.Scope == iospreparation.PhysicalSettingsScope && (physicalPhasePending(d.Record) || !d.Claimed && physicalInspectionClosurePending(d.Record)) {
			return true, nil
		}
		if !d.Claimed {
			continue
		}
		var c contracts.ResourceClosure
		if _, e = n.DB.GetInWorkspace(ctx, "closure", preparationResourceID(d.Record.Plan.ID), workspace, &c); e != nil {
			return false, e
		}
		if !resourceOwnsIOSPreparation(c, d.Record) || c.Status != "closed" || c.ProofRef == "" {
			return true, nil
		}
	}
	return false, nil
}

// CloseIOSPreparations is the mandatory barrier before listener/route shutdown.
// An unavailable component never turns an unresolved preparation into closed.
func (n *Netplane) CloseIOSPreparations(ctx context.Context, workspace, sessionID string) error {
	rows, e := n.iosPreparationDocuments(ctx, workspace, sessionID)
	if e != nil {
		return e
	}
	for _, d := range rows {
		if d.Record.Plan.Scope == iospreparation.PhysicalSettingsScope && !d.Claimed && (physicalPhasePending(d.Record) || physicalInspectionClosurePending(d.Record)) {
			if n.IOSPreparation == nil {
				return iospreparation.ErrPhysicalUnavailable
			}
			r, err := n.IOSPreparation.Close(ctx, workspace, d.Record.Plan.ID)
			if err != nil {
				return err
			}
			if r.State != "closed" {
				return errors.New("IOS_PREPARATION_CLOSURE_PUBLICATION_REQUIRED")
			}
		}
		if !d.Claimed {
			continue
		}
		var c contracts.ResourceClosure
		if _, e = n.DB.GetInWorkspace(ctx, "closure", preparationResourceID(d.Record.Plan.ID), workspace, &c); e != nil {
			return e
		}
		if !resourceOwnsIOSPreparation(c, d.Record) {
			return errors.New("IOS_PREPARATION_RESOURCE_OWNER_CHANGED")
		}
		if c.Status == "closed" && c.ProofRef != "" {
			continue
		}
		if n.IOSPreparation == nil {
			return errors.New("IOS_PREPARATION_COMPONENT_REQUIRED_FOR_RESTORE")
		}
		r, e := n.IOSPreparation.Close(ctx, workspace, d.Record.Plan.ID)
		if e != nil {
			return e
		}
		if r.State != "closed" {
			return errors.New("IOS_PREPARATION_RESTORE_UNCONFIRMED")
		}
		if _, e = n.DB.GetInWorkspace(ctx, "closure", c.ResourceID, workspace, &c); e != nil || c.Status != "closed" || c.ProofRef == "" {
			return preparationError("IOS_PREPARATION_CLOSURE_PUBLICATION_REQUIRED", e)
		}
	}
	return nil
}

type IOSPreparationRecovery struct {
	PlanID                 string
	WorkspaceID            string
	SessionID              string
	OriginalEngineInstance string
	JournalState           string
	ClosureStatus          string
	NeedsReconciliation    bool
}

// RecoverReadOnly is an inventory, not recovery I/O. No SQL resource or platform
// configuration is updated; a new Engine instance/PID proves no proxy retirement.
func (s *IOSPreparationService) RecoverReadOnly(ctx context.Context) ([]IOSPreparationRecovery, error) {
	rows, e := s.n.DB.List(ctx, "ios_capture_preparation", "")
	if e != nil {
		return nil, e
	}
	out := []IOSPreparationRecovery{}
	for _, raw := range rows {
		var d iosPreparationDocument
		if e = contracts.DecodeJSON(raw, &d); e != nil {
			return nil, e
		}
		if !d.Claimed {
			continue
		}
		r, e := s.Get(ctx, d.Record.Plan.Binding.WorkspaceID, d.Record.Plan.ID)
		if e != nil {
			return nil, e
		}
		var c contracts.ResourceClosure
		if _, e = s.n.DB.GetInWorkspace(ctx, "closure", preparationResourceID(r.Plan.ID), r.Plan.Binding.WorkspaceID, &c); e != nil {
			return nil, e
		}
		if !resourceOwnsIOSPreparation(c, r) {
			return nil, errors.New("IOS_PREPARATION_RESOURCE_OWNER_CHANGED")
		}
		out = append(out, IOSPreparationRecovery{PlanID: r.Plan.ID, WorkspaceID: r.Plan.Binding.WorkspaceID, SessionID: r.Plan.Binding.SessionID, OriginalEngineInstance: r.Plan.Binding.EngineInstance, JournalState: r.State, ClosureStatus: c.Status, NeedsReconciliation: c.Status != "closed" || c.ProofRef == ""})
	}
	return out, nil
}
