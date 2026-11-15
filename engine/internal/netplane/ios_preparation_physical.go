package netplane

import (
	"context"
	"errors"
	"net"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	"dev.vilox/engine/internal/store"
)

func (s *IOSPreparationService) planPhysical(ctx context.Context, binding iospreparation.Binding, der []byte, services []string) (iospreparation.Record, error) {
	if s.config.Physical == nil {
		return iospreparation.Record{}, iospreparation.ErrPhysicalUnavailable
	}
	plan, err := iospreparation.NewPhysicalPlan(iospreparation.Request{Binding: binding, CADER: der, ServiceIDs: services})
	if err != nil {
		return iospreparation.Record{}, err
	}
	r := iospreparation.Record{Plan: plan, State: "inspecting", UpdatedAt: store.Now()}
	s.n.mu.Lock()
	_, _, guards, err := s.liveBindingLocked(ctx, binding.WorkspaceID, binding.SessionID, binding.AppID, &binding)
	if err == nil {
		var session Session
		var revision int64
		revision, err = s.n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, binding.WorkspaceID, &session)
		if err == nil {
			// Publish the locator before native inspection. An interrupted phase
			// must remain discoverable even when Prepare never returns a plan.
			session.Capture.Facts.IosPlanID = plan.ID
			session.Capture.Facts.ResourceIDs = []string{preparationResourceID(plan.ID)}
			guards = append(guards, preparationCreateDocument(r), store.Doc{Kind: "network_session", ID: binding.SessionID, Workspace: binding.WorkspaceID, Value: session, Expected: &revision})
			err = s.n.DB.Batch(ctx, guards, "network.ios_physical_inspection_planned", plan.ID, nil)
			if err == nil {
				s.n.listeners[binding.SessionID].session = session
			}
		}
	}
	s.n.mu.Unlock()
	if err != nil {
		return r, err
	}
	return s.physicalPhase(ctx, r, "inspect", nil, &plan.Physical.Desired, "", "")
}

func physicalPhasePending(r iospreparation.Record) bool {
	return r.PhysicalPhase != nil && (r.PhysicalPhase.Result == nil || r.PhysicalPhase.Result.State == "unknown" && r.PhysicalPhase.Result.QuiescenceProofRef == "")
}

func physicalInspectionClosurePending(r iospreparation.Record) bool {
	return r.State == "unresolved" && r.Plan.Scope == iospreparation.PhysicalSettingsScope && r.PhysicalPhase != nil &&
		r.PhysicalPhase.Request.Kind == "inspect" && r.PhysicalPhase.Result != nil && r.PhysicalPhase.Result.State == "unknown"
}

// An inspection can retire without a configuration restore only when its exact
// producer proved both no saved write and quiescence. Its action verdict stays
// unknown; callers must additionally require that the plan was never claimed.
func physicalInspectionNoSave(r iospreparation.Record) bool {
	if r.State != "unresolved" || r.Plan.Scope != iospreparation.PhysicalSettingsScope || r.Plan.Physical == nil || r.Plan.Physical.Original != nil || r.PhysicalPhase == nil {
		return false
	}
	request, result := r.PhysicalPhase.Request, r.PhysicalPhase.Result
	return request.PhaseID != "" && request.Kind == "inspect" && request.PlanID == r.Plan.ID && request.PlanHash == r.Plan.Hash && request.Binding == r.Plan.Binding &&
		request.Original == nil && request.Expected == nil && request.Desired != nil && captureHash(*request.Desired) == captureHash(r.Plan.Physical.Desired) &&
		request.AttemptID == "" && request.EndpointID == "" && request.ReconcilesPhaseID == "" &&
		result != nil && result.PhaseID == request.PhaseID && result.State == "unknown" && result.ProofRef != "" && result.QuiescenceProofRef != ""
}

func (s *IOSPreparationService) physicalPhase(ctx context.Context, expected iospreparation.Record, kind string, before, desired *iospreparation.PhysicalWiFiSnapshot, attempt, endpoint string) (iospreparation.Record, error) {
	if s.config.Physical == nil {
		return expected, iospreparation.ErrPhysicalUnavailable
	}
	s.n.mu.Lock()
	d, revision, err := s.document(ctx, expected.Plan.Binding.WorkspaceID, expected.Plan.ID)
	if err != nil || d.Record.Plan.Hash != expected.Plan.Hash {
		s.n.mu.Unlock()
		return d.Record, preparationError("IOS_PHYSICAL_CONFIGURATION_OWNER_CHANGED", err)
	}
	r := d.Record
	if !physicalPhasePending(r) {
		if captureHash(r) != captureHash(expected) {
			s.n.mu.Unlock()
			return r, store.ErrConflict
		}
		request := iospreparation.PhysicalPhaseRequest{PhaseID: store.ID("ios_proxy_phase"), PlanID: r.Plan.ID, PlanHash: r.Plan.Hash, Binding: r.Plan.Binding, Kind: kind, Original: r.Plan.Physical.Original, Expected: before, Desired: desired, AttemptID: attempt, EndpointID: endpoint}
		if r.PhysicalPhase != nil && r.PhysicalPhase.Result != nil && r.PhysicalPhase.Result.State == "unknown" {
			request.ReconcilesPhaseID = r.PhysicalPhase.Request.PhaseID
		} else if r.State == "unresolved" && r.PhysicalPhase != nil {
			request.ReconcilesPhaseID = r.PhysicalPhase.Request.ReconcilesPhaseID
		}
		r.PhysicalPhase = &iospreparation.PhysicalPhaseState{Request: request, StartedAt: store.Now()}
		r.Operation, r.ErrorCode = kind, ""
		switch kind {
		case "inspect":
			r.State = "inspecting"
		case "apply":
			r.State = "applying"
		case "switch":
			r.State = "switching"
		case "restore", "detach":
			r.State = "restoring"
		}
		if kind != "inspect" && kind != "verify" {
			r.ProxyVerified, r.Detached = false, false
		}
		r.UpdatedAt = store.Now()
		d.Record = r
		err = s.n.DB.Batch(ctx, []store.Doc{{Kind: "ios_capture_preparation", ID: r.Plan.ID, Workspace: r.Plan.Binding.WorkspaceID, Value: d, Expected: &revision}}, "network.ios_physical_phase_planned", r.PhysicalPhase.Request.PhaseID, nil)
	}
	s.n.mu.Unlock()
	if err != nil {
		return r, err
	}
	request := r.PhysicalPhase.Request
	// A pending phase is always queried with its original request, even when
	// this caller asked for verify/close. It cannot become a replacement write.
	result, phaseErr := s.config.Physical.RunPhase(ctx, request)
	if result.PhaseID != request.PhaseID || result.State != "completed" && result.State != "rejected" && result.State != "unknown" {
		result = iospreparation.PhysicalPhaseResult{PhaseID: request.PhaseID, State: "unknown", ErrorCode: "IOS_PHYSICAL_PHASE_RESULT_UNCONFIRMED"}
	}
	if result.State == "completed" && (result.Snapshot == nil || result.ProofRef == "" || result.QuiescenceProofRef == "" || len(result.ObservationRefs) == 0) {
		result.State, result.ErrorCode = "unknown", "IOS_PHYSICAL_SAVED_READBACK_REQUIRED"
	}
	if result.State == "unknown" && result.QuiescenceProofRef == "" {
		// A concurrent query can observe the original phase before its producer
		// exits. Do not mutate its admission document while it can still act.
		code := result.ErrorCode
		if code == "" {
			code = "IOS_PHYSICAL_PHASE_UNCONFIRMED"
		}
		r.State, r.ProxyVerified, r.ErrorCode = "unresolved", false, code
		return r, errors.Join(phaseErr, errors.New(code))
	}
	s.n.mu.Lock()
	d, revision, err = s.document(ctx, r.Plan.Binding.WorkspaceID, r.Plan.ID)
	if err == nil && (d.Record.Plan.Hash != r.Plan.Hash || d.Record.PhysicalPhase == nil || captureHash(d.Record.PhysicalPhase.Request) != captureHash(request)) {
		err = errors.New("IOS_PHYSICAL_PHASE_OWNER_CHANGED")
	}
	if err == nil {
		// A concurrent query cannot downgrade the completed original result.
		if d.Record.PhysicalPhase.Result != nil && d.Record.PhysicalPhase.Result.State != "unknown" {
			result = *d.Record.PhysicalPhase.Result
		}
		r = d.Record
		r.PhysicalPhase.Result = &result
		if result.State != "unknown" {
			r.PhysicalPhase.FinishedAt = store.Now()
		}
		r.ErrorCode = result.ErrorCode
		r.UpdatedAt = store.Now()
		if result.State != "completed" {
			r.State, r.ProxyVerified = "unresolved", false
			if result.State == "rejected" && result.ProofRef != "" && (request.Kind == "inspect" || request.Kind == "apply") {
				r.State = "rejected"
			}
		} else if request.Kind == "inspect" {
			if err = iospreparation.ValidatePhysicalOriginal(result.Snapshot); err != nil {
				r.State, r.ErrorCode = "rejected", err.Error()
			} else {
				r.Plan.Physical.Original = result.Snapshot
				r.Plan.Physical.Desired.NetworkName = result.Snapshot.NetworkName
				r.Plan.Hash = iospreparation.PlanHash(r.Plan)
				r.State, r.Operation = "planned", ""
			}
		} else if !iospreparation.PhysicalSnapshotMatches(result.Snapshot, request.Desired) {
			r.State, r.ProxyVerified, r.ErrorCode = "unresolved", false, "IOS_PHYSICAL_SAVED_CONFIGURATION_MISMATCH"
		} else {
			r.PhysicalReadback = result.Snapshot
			switch request.Kind {
			case "restore":
				r.State, r.ProxyVerified, r.RestoreVerified, r.Detached, r.EndpointAddress = "closed", false, true, true, ""
			case "detach":
				r.State, r.ProxyVerified, r.Detached, r.EndpointAddress = "detached", false, true, ""
			default:
				if request.Desired.Proxy.Mode == "manual" {
					r.State, r.ProxyVerified, r.Detached = "proxy_configured", true, false
					r.EndpointAddress = net.JoinHostPort(*request.Desired.Proxy.Server, *request.Desired.Proxy.Port)
				} else {
					r.State, r.ProxyVerified, r.Detached, r.EndpointAddress = "detached", false, true, ""
				}
			}
		}
		d.Record = r
		persistErr := s.n.DB.Batch(context.WithoutCancel(ctx), []store.Doc{{Kind: "ios_capture_preparation", ID: r.Plan.ID, Workspace: r.Plan.Binding.WorkspaceID, Value: d, Expected: &revision}}, "network.ios_physical_phase_observed", request.PhaseID, nil)
		err = errors.Join(err, persistErr)
	}
	s.n.mu.Unlock()
	if err != nil {
		return r, err
	}
	if err = s.publish(ctx, r); err != nil {
		return r, err
	}
	if result.State != "completed" || r.State == "unresolved" || r.State == "rejected" {
		if r.ErrorCode == "" {
			r.ErrorCode = "IOS_PHYSICAL_CONFIGURATION_UNCONFIRMED"
		}
		return r, errors.Join(phaseErr, errors.New(r.ErrorCode))
	}
	return r, phaseErr
}

func (s *IOSPreparationService) applyPhysical(ctx context.Context, r iospreparation.Record, authorization iospreparation.Authorization) (iospreparation.Record, error) {
	if authorization.PlanHash != r.Plan.Hash || authorization.BindingHash != r.Plan.BindingHash {
		return r, iospreparation.ErrAuthorization
	}
	if physicalPhasePending(r) {
		return s.physicalPhase(ctx, r, "apply", nil, nil, "", "")
	}
	if r.State != "planned" {
		return r, nil
	}
	if err := iospreparation.ValidatePhysicalOriginal(r.Plan.Physical.Original); err != nil {
		return r, err
	}
	if err := s.claim(ctx, r); err != nil {
		return r, err
	}
	return s.physicalPhase(ctx, r, "apply", r.Plan.Physical.Original, &r.Plan.Physical.Desired, "", "")
}

func (s *IOSPreparationService) verifyPhysical(ctx context.Context, r iospreparation.Record) (iospreparation.Record, error) {
	if physicalPhasePending(r) {
		return s.physicalPhase(ctx, r, "verify", nil, nil, "", "")
	}
	if r.State == "planned" || r.State == "closed" || r.State == "rejected" {
		return r, nil
	}
	if r.Plan.Physical.Original == nil {
		return r, errors.New("IOS_PHYSICAL_ORIGINAL_SNAPSHOT_REQUIRED")
	}
	desired := r.PhysicalReadback
	if r.State == "unresolved" && r.PhysicalPhase != nil && r.PhysicalPhase.Request.Desired != nil {
		desired = r.PhysicalPhase.Request.Desired
	}
	if desired == nil {
		desired = &r.Plan.Physical.Desired
	}
	attempt, endpoint, err := s.physicalPhaseOwner(ctx, r)
	if err != nil {
		return r, err
	}
	return s.physicalPhase(ctx, r, "verify", desired, desired, attempt, endpoint)
}

// A fresh reconciliation may use only the still-active original Run hold.
// After its proven release, a manual owner obtains its own phase hold instead.
func (s *IOSPreparationService) physicalPhaseOwner(ctx context.Context, r iospreparation.Record) (string, string, error) {
	if r.PhysicalPhase == nil || r.PhysicalPhase.Request.AttemptID == "" {
		return "", "", nil
	}
	request := r.PhysicalPhase.Request
	var attempt contracts.Attempt
	if _, err := s.n.DB.GetInWorkspace(ctx, "attempt", request.AttemptID, r.Plan.Binding.WorkspaceID, &attempt); err != nil {
		return "", "", err
	}
	var hold contracts.Hold
	if _, err := s.n.DB.GetInWorkspace(ctx, "hold", attempt.HoldID, r.Plan.Binding.WorkspaceID, &hold); err != nil {
		return "", "", err
	}
	if attempt.SealedAt == "" && hold.State == "active" && hold.OwnerKind == "run" && hold.OwnerID == attempt.RunID && hold.DeviceID == r.Plan.Binding.DeviceID {
		return request.AttemptID, request.EndpointID, nil
	}
	var session Session
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Binding.SessionID, r.Plan.Binding.WorkspaceID, &session); err != nil {
		return "", "", err
	}
	if hold.State == "released" && hold.ReleaseProof != "" && session.Owner.RunID == "" {
		return "", "", nil
	}
	return "", "", errors.New("IOS_PHYSICAL_ORIGINAL_PHASE_OWNER_UNRESOLVED")
}

func (s *IOSPreparationService) closePhysical(ctx context.Context, r iospreparation.Record) (iospreparation.Record, error) {
	var phaseErr error
	if physicalPhasePending(r) {
		r, phaseErr = s.physicalPhase(ctx, r, "restore", nil, nil, "", "")
		if phaseErr != nil && !physicalInspectionNoSave(r) {
			return r, phaseErr
		}
	}
	if r.State == "closed" {
		return r, s.publish(ctx, r)
	}
	d, _, err := s.document(ctx, r.Plan.Binding.WorkspaceID, r.Plan.ID)
	if err != nil {
		return r, err
	}
	if phaseErr != nil && (d.Claimed || !physicalInspectionNoSave(d.Record) || captureHash(d.Record) != captureHash(r)) {
		return r, phaseErr
	}
	if !d.Claimed && physicalInspectionClosurePending(d.Record) {
		if !physicalInspectionNoSave(d.Record) {
			return r, errors.New("IOS_PHYSICAL_INSPECTION_NO_SAVE_PROOF_REQUIRED")
		}
		// Close only the unclaimed preparation lifecycle. Preserve the original
		// unknown phase/input and error; no configuration or lease was acquired.
		r = d.Record
		r.State = "closed"
		return r, s.publish(ctx, r)
	}
	if !d.Claimed || r.State == "planned" || r.State == "rejected" {
		r.State, r.ErrorCode = "closed", ""
		return r, s.publish(ctx, r)
	}
	if r.Plan.Physical.Original == nil {
		return r, errors.New("IOS_PHYSICAL_ORIGINAL_SNAPSHOT_REQUIRED")
	}
	before := r.PhysicalReadback
	if before == nil {
		before = &r.Plan.Physical.Desired
	}
	attempt, endpoint, err := s.physicalPhaseOwner(ctx, r)
	if err != nil {
		return r, err
	}
	return s.physicalPhase(ctx, r, "restore", before, r.Plan.Physical.Original, attempt, endpoint)
}

// SetEndpoint is the single platform selection boundary for attempt switching,
// detach and manual return. Physical writes use the same original plan/lease.
func (s *IOSPreparationService) SetEndpoint(ctx context.Context, workspace, id, address string, endpoint ...contracts.NetworkAttemptEndpoint) (iospreparation.Record, error) {
	r, err := s.Get(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.Plan.Scope != iospreparation.PhysicalSettingsScope {
		return s.manager.SetEndpoint(ctx, id, address)
	}
	if physicalPhasePending(r) {
		r, err = s.physicalPhase(ctx, r, "switch", nil, nil, "", "")
		if err != nil {
			return r, err
		}
	}
	if r.State == "unresolved" && address != "" {
		return r, errors.New("IOS_PHYSICAL_CONFIGURATION_READBACK_RECONCILIATION_REQUIRED")
	}
	if r.Plan.Physical.Original == nil || r.State == "closed" || r.State == "planned" || r.State == "rejected" {
		return r, errors.New("IOS_PHYSICAL_CONFIGURATION_NOT_ACTIVE")
	}
	kind := "switch"
	desired := r.Plan.Physical.Original
	if address != "" {
		value, e := iospreparation.PhysicalEndpoint(address, desired.NetworkName)
		if e != nil {
			return r, e
		}
		desired = &value
	} else {
		kind = "detach"
	}
	attempt, endpointID := "", ""
	if len(endpoint) != 0 {
		attempt, endpointID = endpoint[0].AttemptID, endpoint[0].EndpointID
	}
	if r.PhysicalPhase != nil && r.PhysicalPhase.Result != nil && r.PhysicalPhase.Result.State == "completed" && r.PhysicalPhase.Request.AttemptID == attempt && r.PhysicalPhase.Request.EndpointID == endpointID && (address == "" && r.Detached || address != "" && r.ProxyVerified && r.EndpointAddress == address) {
		return r, nil
	}
	before := r.PhysicalReadback
	if before == nil {
		return r, errors.New("IOS_PHYSICAL_OWNED_CONFIGURATION_READBACK_REQUIRED")
	}
	return s.physicalPhase(ctx, r, kind, before, desired, attempt, endpointID)
}

func physicalConfigurationFacts(r iospreparation.Record) *contracts.IOSNetworkConfiguration {
	if r.Plan.Scope != iospreparation.PhysicalSettingsScope || r.Plan.Physical == nil || r.Plan.Physical.Original == nil {
		return nil
	}
	convert := func(p iospreparation.PhysicalProxyConfiguration) contracts.IOSWiFiProxyConfiguration {
		return contracts.IOSWiFiProxyConfiguration{Mode: p.Mode, Server: p.Server, Port: p.Port, Authentication: p.Authentication, PacURL: p.PACURL}
	}
	state := r.State
	if state == "proxy_configured" {
		state = "ready"
	}
	out := &contracts.IOSNetworkConfiguration{PlanID: r.Plan.ID, PlanHash: r.Plan.Hash, State: state, NetworkName: r.Plan.Physical.Desired.NetworkName, Desired: convert(r.Plan.Physical.Desired.Proxy), ErrorCode: r.ErrorCode}
	if r.Plan.Physical.Original != nil {
		out.Original = convert(r.Plan.Physical.Original.Proxy)
	}
	if r.PhysicalReadback != nil && r.PhysicalPhase != nil && r.PhysicalPhase.Result != nil && r.PhysicalPhase.Result.State == "completed" {
		out.ReadbackProofRef = r.PhysicalPhase.Result.ProofRef
		if r.RestoreVerified {
			out.RestoreProofRef = r.PhysicalPhase.Result.ProofRef
		}
	}
	return out
}

func physicalPlanResourceKey(r iospreparation.Record) string {
	return "ios-wifi-proxy-plan:" + r.Plan.ID + ":" + r.Plan.Hash
}

func bindPhysicalCapturePlan(c *contracts.NetworkSessionCapture, r iospreparation.Record) {
	if r.Plan.Scope != iospreparation.PhysicalSettingsScope || r.Plan.Physical == nil || r.Plan.Physical.Original == nil {
		return
	}
	key := physicalPlanResourceKey(r)
	if !slices.Contains(c.Scope.ResourceKeys, key) {
		c.Scope.ResourceKeys = append(slices.Clone(c.Scope.ResourceKeys), key)
		slices.Sort(c.Scope.ResourceKeys)
	}
	c.ScopeHash = captureHash(c.Scope)
}
