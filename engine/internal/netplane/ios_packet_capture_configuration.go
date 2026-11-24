package netplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var iosAbsentConfigurationHash = func() string {
	digest := sha256.Sum256([]byte("absent"))
	return hex.EncodeToString(digest[:])
}()

// The saved VPN profile outlives individual packet producers. Its original
// baseline and restore request never become a later capture's Stop receipt.
type iosPacketConfigurationLease struct {
	WorkspaceID                   string                                         `json:"workspaceId"`
	SessionID                     string                                         `json:"sessionId"`
	PrincipalID                   string                                         `json:"principalId"`
	Device                        contracts.Device                               `json:"device"`
	SourceIdentity                contracts.IOSPacketTunnelSourceIdentity        `json:"sourceIdentity"`
	BaselineHash                  string                                         `json:"baselineHash"`
	PersistentConfigurationHash   string                                         `json:"persistentConfigurationHash"`
	PolicyHash                    string                                         `json:"policyHash"`
	EngineInstance                string                                         `json:"engineInstance"`
	ApprovedGrant                 contracts.NetworkCaptureGrant                  `json:"approvedGrant"`
	LastCaptureID                 string                                         `json:"lastCaptureId"`
	RestoreRequestID              string                                         `json:"restoreRequestId,omitempty"`
	RestorePreparationID          string                                         `json:"restorePreparationId,omitempty"`
	RestoreControlBootstrapSHA256 string                                         `json:"restoreControlBootstrapSHA256,omitempty"`
	RestorePending                bool                                           `json:"restorePending"`
	RestoreResult                 *contracts.NativeIOSConfigurationRestoreResult `json:"restoreResult,omitempty"`
	Closed                        bool                                           `json:"closed"`
	ProofRef                      string                                         `json:"proofRef,omitempty"`
}

func iosPacketLeaseResource(lease iosPacketConfigurationLease) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: lease.SessionID + ":ios-packet-configuration", Kind: "ios_packet_configuration_lease", OwnerScope: "network_session", OwnerID: lease.SessionID, DeviceID: lease.Device.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"leaseId": lease.SessionID, "sessionId": lease.SessionID, "configurationId": lease.SourceIdentity.ConfigurationID, "baselineHash": lease.BaselineHash, "persistentConfigurationHash": lease.PersistentConfigurationHash, "sourceIdentityHash": captureHash(lease.SourceIdentity), "engineInstance": lease.EngineInstance}}
}

// Called in the original native Prepare admission CAS, before any configuration
// save. Later captures may retain only this exact source and original baseline.
func (s *IOSPacketCaptureService) configurationLeaseDocs(ctx context.Context, r iosPacketCaptureRecord) ([]store.Doc, error) {
	if r.Plan.IOSPacketTunnelPlan == nil {
		return nil, errors.New("IOS_PACKET_CAPTURE_PLAN_REQUIRED")
	}
	plan := r.Plan.IOSPacketTunnelPlan
	if plan.ConfigurationLeaseID != r.Plan.Owner.NetworkSessionID {
		return nil, errors.New("IOS_PACKET_CONFIGURATION_LEASE_OWNER_CHANGED")
	}
	var lease iosPacketConfigurationLease
	revision, err := s.n.DB.GetInWorkspace(ctx, "ios_packet_configuration_lease", plan.ConfigurationLeaseID, r.WorkspaceID, &lease)
	if errors.Is(err, store.ErrNotFound) {
		lease = iosPacketConfigurationLease{WorkspaceID: r.WorkspaceID, SessionID: r.Plan.Owner.NetworkSessionID, PrincipalID: r.PrincipalID, Device: r.Device, SourceIdentity: plan.SourceIdentity, BaselineHash: plan.ConfigurationBaselineHash, PersistentConfigurationHash: plan.PersistentConfigurationHash, PolicyHash: plan.AuthorizationPolicyHash, EngineInstance: r.EngineInstance, LastCaptureID: r.Plan.Owner.CaptureID}
		resource := iosPacketLeaseResource(lease)
		return []store.Doc{{Kind: "ios_packet_configuration_lease", ID: lease.SessionID, Workspace: r.WorkspaceID, CreateOnly: true, Value: lease}, {Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, CreateOnly: true, Value: resource}}, nil
	}
	if err != nil {
		return nil, err
	}
	if lease.Closed || lease.RestoreRequestID != "" || lease.SessionID != r.Plan.Owner.NetworkSessionID || lease.WorkspaceID != r.WorkspaceID || lease.PrincipalID != r.PrincipalID || lease.Device.DeviceID != r.Device.DeviceID || lease.Device.PlatformIdentityRef != r.Device.PlatformIdentityRef || !sameIOSAgentControl(lease.Device, r.Device) || captureHash(lease.SourceIdentity) != captureHash(plan.SourceIdentity) || lease.BaselineHash != plan.ConfigurationBaselineHash || lease.PersistentConfigurationHash != plan.PersistentConfigurationHash || lease.EngineInstance != r.EngineInstance {
		return nil, errors.New("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
	}
	lease.LastCaptureID = r.Plan.Owner.CaptureID
	return []store.Doc{{Kind: "ios_packet_configuration_lease", ID: lease.SessionID, Workspace: r.WorkspaceID, Expected: &revision, Value: lease}}, nil
}

func (s *IOSPacketCaptureService) leaseAuthorizationDocs(ctx context.Context, r iosPacketCaptureRecord, session Session) ([]store.Doc, error) {
	var lease iosPacketConfigurationLease
	revision, err := s.n.DB.GetInWorkspace(ctx, "ios_packet_configuration_lease", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &lease)
	if err != nil {
		return nil, err
	}
	if lease.Closed || lease.RestoreRequestID != "" || lease.LastCaptureID != r.Plan.Owner.CaptureID || r.Plan.IOSPacketTunnelPlan == nil {
		return nil, errors.New("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
	}
	lease.PolicyHash = r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash
	lease.ApprovedGrant = session.Capture.Grant
	return []store.Doc{{Kind: "ios_packet_configuration_lease", ID: lease.SessionID, Workspace: r.WorkspaceID, Expected: &revision, Value: lease}}, nil
}

func (s *IOSPacketCaptureService) leaseRecord(ctx context.Context, workspace, sessionID string) (iosPacketConfigurationLease, int64, error) {
	var lease iosPacketConfigurationLease
	revision, err := s.n.DB.GetInWorkspace(ctx, "ios_packet_configuration_lease", sessionID, workspace, &lease)
	if err == nil && (lease.SessionID != sessionID || lease.WorkspaceID != workspace || lease.Device.Platform != "ios" || lease.SourceIdentity.ConfigurationID == "" || lease.PersistentConfigurationHash == "" || (lease.BaselineHash != iosAbsentConfigurationHash && lease.BaselineHash != lease.PersistentConfigurationHash)) {
		err = errors.New("IOS_PACKET_CONFIGURATION_LEASE_OWNER_CHANGED")
	}
	return lease, revision, err
}

// RestoreSession runs only after all captures are closed. The caller owns the
// authorized Session close/source-exit lane; the original approval retains the
// exact resource and restore operation across later binding or Run cleanup.
func (s *IOSPacketCaptureService) RestoreSession(ctx context.Context, workspace, sessionID string) error {
	unlock := s.lock("configuration:" + sessionID)
	defer unlock()
	lease, revision, err := s.leaseRecord(ctx, workspace, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		s.identities.Delete(sessionID)
		return nil
	}
	if err != nil {
		return err
	}
	if lease.Closed && lease.RestoreResult != nil {
		err = s.verifyRestoredLease(ctx, lease)
		if err == nil {
			s.identities.Delete(sessionID)
		}
		return err
	}
	var session Session
	sessionRevision, err := s.n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil {
		return err
	}
	if session.DeviceID != lease.Device.DeviceID || sessionPrincipal(session) != lease.PrincipalID {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_AUTHORITY_CHANGED")
	}
	grant := lease.ApprovedGrant
	if grant.ScopeHash != "" && (captureHash(grant.Scope) != grant.ScopeHash || grant.ApprovedBy != lease.PrincipalID || grant.Scope.SessionID != sessionID || grant.Scope.WorkspaceID != workspace || !slices.Contains(grant.Scope.Operations, "restore") || !slices.Contains(grant.Scope.ResourceKeys, iosPacketSourceKey(lease.SourceIdentity)) || !slices.Contains(grant.Scope.ResourceKeys, iosPacketPolicyKey(lease.PolicyHash))) {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_AUTHORITY_CHANGED")
	}
	rows, err := s.n.DB.List(ctx, "ios_packet_capture", workspace)
	if err != nil {
		return err
	}
	profilePreviouslyObserved := lease.BaselineHash == lease.PersistentConfigurationHash
	for _, raw := range rows {
		var capture iosPacketCaptureRecord
		if err = contracts.DecodeJSON(raw, &capture); err != nil {
			return err
		}
		if capture.Plan.Owner.NetworkSessionID != sessionID {
			continue
		}
		if !capture.Closed {
			return errors.New("IOS_PACKET_CONFIGURATION_CAPTURE_STILL_LIVE")
		}
		if facts := capture.Result.IosPacketTunnel; facts != nil && facts.ConfigurationPresence == "present" {
			profilePreviouslyObserved = true
		}
	}
	adapter, ok := s.config.Adapter.(providers.IOSConfigurationLeaseAdapter)
	if !ok {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_UNAVAILABLE")
	}
	device, nativeController, restoreGuards, err := s.configurationController(ctx, lease, session)
	if err != nil {
		return err
	}
	queryOnly := lease.RestoreRequestID != ""
	if !queryOnly {
		lease.RestoreRequestID = store.ID("ios_configuration_restore")
		lease.RestorePending = true
		lease.RestorePreparationID, lease.RestoreControlBootstrapSHA256 = nativeController, device.IosAgentControl.BootstrapSHA256
		intent := map[string]any{"leaseId": sessionID, "requestId": lease.RestoreRequestID, "baselineHash": lease.BaselineHash}
		admission := restoreGuards
		// An inactive capture does not return a configuration lease. Re-enter
		// the ordinary restore admission if a closure has no native receipt.
		if lease.Closed {
			resource, resourceRevision, loadErr := s.configurationLeaseClosure(ctx, lease)
			if loadErr != nil {
				return loadErr
			}
			if resource.Status != "closed" || resource.ProofRef == "" || resource.ProofRef != lease.ProofRef {
				return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_UNCONFIRMED")
			}
			intent["supersededProofRef"] = resource.ProofRef
			resource = iosPacketLeaseResource(lease)
			lease.Closed, lease.ProofRef = false, ""
			admission = append(admission, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &resourceRevision, Value: resource})
		}
		if err = s.n.DB.Batch(ctx, append(admission, store.Doc{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sessionRevision, ReadOnly: true}, store.DeviceBindingGuard(device), store.Doc{Kind: "ios_packet_configuration_lease", ID: sessionID, Workspace: workspace, Expected: &revision, Value: lease}), "network.ios_packet_configuration_restore_intent", sessionID, intent); err != nil {
			return err
		}
	}
	if lease.RestorePreparationID == "" || lease.RestoreControlBootstrapSHA256 == "" {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_OWNER_UNCONFIRMED")
	}
	request := contracts.NativeIOSConfigurationRestoreRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: lease.RestorePreparationID, ControllerPreparationID: nativeController, RequestID: lease.RestoreRequestID, QueryOnly: queryOnly, NetworkSessionID: sessionID, LeaseID: sessionID, SourceIdentity: lease.SourceIdentity, BaselineHash: lease.BaselineHash, PersistentConfigurationHash: lease.PersistentConfigurationHash}
	result, callErr := adapter.NetworkCaptureConfigurationRestore(ctx, device, request)
	if callErr != nil {
		return callErr
	}
	if contracts.Validate("NativeIOSConfigurationRestoreResult", result) != nil || result.DeviceID != request.DeviceID || result.PreparationID != request.PreparationID || result.RequestID != request.RequestID || result.NetworkSessionID != request.NetworkSessionID || result.LeaseID != request.LeaseID || result.BaselineHash != request.BaselineHash || captureHash(result.SourceIdentity) != captureHash(request.SourceIdentity) || result.Operation.RequestID != request.RequestID {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_RECEIPT_INVALID")
	}
	if facts := result.ConfigurationLease; facts != nil && (facts.LeaseID != request.LeaseID || facts.NetworkSessionID != sessionID || facts.ConfigurationID != lease.SourceIdentity.ConfigurationID || facts.BaselineHash != lease.BaselineHash) {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_RECEIPT_INVALID")
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	current, currentRevision, err := s.leaseRecord(persist, workspace, sessionID)
	if err != nil {
		return err
	}
	if current.RestoreRequestID != lease.RestoreRequestID || current.Closed {
		return store.ErrConflict
	}
	current.RestoreResult = &result
	current.RestorePending = result.Operation.State != "completed" && result.Operation.State != "failed"
	if err = s.n.DB.Batch(persist, append(restoreGuards, store.DeviceBindingGuard(device), store.Doc{Kind: "ios_packet_configuration_lease", ID: sessionID, Workspace: workspace, Expected: &currentRevision, Value: current}), "network.ios_packet_configuration_restore_observed", sessionID, map[string]any{"leaseId": sessionID, "requestId": lease.RestoreRequestID, "result": result}); err != nil {
		return err
	}
	if result.Operation.State != "completed" || result.ConfigurationLease == nil || !result.ConfigurationRestored || result.ConfigurationLease.State != "restored" || result.ConfigurationLease.ConfigurationHash != result.ConfigurationRestoredHash || result.ConfigurationLease.ObservedAt == "" || result.ConfigurationObservedAt == "" || result.OSStatusObservedAt == "" ||
		!((result.ConfigurationPresence == "absent" && result.SystemVPNStatus == "invalid" && !profilePreviouslyObserved && lease.BaselineHash == iosAbsentConfigurationHash && result.ConfigurationRestoredHash == iosAbsentConfigurationHash) ||
			(result.ConfigurationPresence == "present" && result.SystemVPNStatus == "disconnected" && result.ConfigurationRestoredHash == lease.PersistentConfigurationHash)) {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_UNCONFIRMED")
	}
	return s.closeRestoredLease(persist, current)
}

func (s *IOSPacketCaptureService) verifyRestoredLease(ctx context.Context, lease iosPacketConfigurationLease) error {
	resource, _, err := s.configurationLeaseClosure(ctx, lease)
	if err != nil {
		return err
	}
	if !lease.Closed || lease.RestoreResult == nil || !lease.RestoreResult.ConfigurationRestored ||
		resource.Status != "closed" || resource.ProofRef != lease.ProofRef ||
		lease.ProofRef != "ios-packet-configuration-restored:"+lease.SessionID+":"+captureHash(lease.RestoreResult) {
		return errors.New("IOS_PACKET_CONFIGURATION_RESTORE_UNCONFIRMED")
	}
	return nil
}

func (s *IOSPacketCaptureService) configurationLeaseClosure(ctx context.Context, lease iosPacketConfigurationLease) (contracts.ResourceClosure, int64, error) {
	want := iosPacketLeaseResource(lease)
	var resource contracts.ResourceClosure
	revision, err := s.n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, lease.WorkspaceID, &resource)
	if err == nil && (resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata)) {
		err = errors.New("IOS_PACKET_CONFIGURATION_LEASE_OWNER_CHANGED")
	}
	return resource, revision, err
}

func (s *IOSPacketCaptureService) closeRestoredLease(ctx context.Context, lease iosPacketConfigurationLease) error {
	current, revision, err := s.leaseRecord(ctx, lease.WorkspaceID, lease.SessionID)
	if err != nil {
		return err
	}
	if captureHash(current) != captureHash(lease) {
		return store.ErrConflict
	}
	resource, resourceRevision, err := s.configurationLeaseClosure(ctx, lease)
	if err != nil {
		return err
	}
	lease.Closed = true
	lease.ProofRef = "ios-packet-configuration-restored:" + lease.SessionID + ":" + captureHash(lease.RestoreResult)
	resource.Status, resource.ProofRef = "closed", lease.ProofRef
	err = s.n.DB.Batch(ctx, []store.Doc{{Kind: "ios_packet_configuration_lease", ID: lease.SessionID, Workspace: lease.WorkspaceID, Expected: &revision, Value: lease}, {Kind: "closure", ID: resource.ResourceID, Workspace: lease.WorkspaceID, Expected: &resourceRevision, Value: resource}}, "network.ios_packet_configuration_restored", lease.SessionID, map[string]any{"leaseId": lease.SessionID, "proofRef": lease.ProofRef})
	if err == nil {
		s.identities.Delete(lease.SessionID)
	}
	return err
}

// The last source still binds the persistent Agent/extension and original
// configuration epoch after its control Runner has been replaced. All capture
// sources must already be closed before this independently approved effect.
func (s *IOSPacketCaptureService) configurationController(ctx context.Context, lease iosPacketConfigurationLease, session Session) (contracts.Device, string, []store.Doc, error) {
	r, _, err := s.record(ctx, lease.WorkspaceID, lease.LastCaptureID)
	if err != nil {
		return contracts.Device{}, "", nil, err
	}
	if !r.Closed || !r.RootAdmitted || r.Plan.Owner.NetworkSessionID != lease.SessionID || r.Plan.IOSPacketTunnelPlan == nil ||
		captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity) != captureHash(lease.SourceIdentity) {
		return contracts.Device{}, "", nil, errors.New("IOS_PACKET_CONFIGURATION_CAPTURE_STILL_LIVE")
	}
	current, nativeController, docs, err := s.boundSourceController(ctx, r, true)
	if err != nil {
		return current, "", nil, err
	}
	if current.ActiveInputID != "" {
		return current, "", nil, errors.New("DEVICE_BUSY")
	}
	if current.HoldID != "" {
		var hold contracts.Hold
		hr, err := s.n.DB.GetInWorkspace(ctx, "hold", current.HoldID, lease.WorkspaceID, &hold)
		if err != nil {
			return current, "", nil, err
		}
		ownedBySession := session.Owner.Kind == "run" &&
			hold.OwnerKind == "run" &&
			hold.OwnerID == session.Owner.RunID ||
			session.Owner.Kind == "manual" &&
				hold.OwnerKind == "manual" &&
				hold.PrincipalID == session.Owner.PrincipalID &&
				sessionPrincipal(session) == hold.PrincipalID ||
			hold.OwnerKind == "management" &&
				hold.OwnerID == nativeController &&
				hold.PrincipalID == sessionPrincipal(session)
		if !ownedBySession || hold.DeviceID != current.DeviceID || hold.WorkspaceID != lease.WorkspaceID ||
			hold.SessionID != current.SessionID || hold.Epoch != current.Epoch || (hold.State != "active" && hold.State != "needs_attention") {
			return current, "", nil, errors.New("DEVICE_BUSY")
		}
		docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: lease.WorkspaceID, Expected: &hr, ReadOnly: true})
	}
	if nativeController != r.Plan.Owner.PreparationID {
		closedDocs, _, closed, closeErr := s.controlSourceClosed(ctx, r)
		if closeErr != nil {
			return current, "", nil, closeErr
		}
		if !closed {
			return current, "", nil, errors.New("IOS_PACKET_ORIGINAL_CONTROL_SOURCE_NOT_CLOSED")
		}
		docs = append(docs, closedDocs...)
	}
	return current, nativeController, docs, nil
}
