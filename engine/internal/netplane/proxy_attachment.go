package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"slices"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// The emulator setting belongs to the user. This journal owns only admission
// from the Session's fixed HTTP endpoint into one immutable binding at a time.
// It neither starts a VPN nor claims to read or restore the emulator setting.
type proxyAttachment struct {
	ID         string               `json:"id"`
	Workspace  string               `json:"workspaceId"`
	SessionID  string               `json:"sessionId"`
	Generation string               `json:"generation"`
	Device     contracts.Device     `json:"device"`
	Route      contracts.ProxyRoute `json:"route"`
	ScopeHash  string               `json:"scopeHash"`
	PreparedAt string               `json:"preparedAt"`
	State      string               `json:"state"`
	FlowID     string               `json:"flowId,omitempty"`
	BindingID  string               `json:"bindingId,omitempty"`
	RunID      string               `json:"runId,omitempty"`
	AttemptID  string               `json:"attemptId,omitempty"`
	ProofRef   string               `json:"proofRef,omitempty"`
}

type proxyAttachmentOwner struct {
	ID        string `json:"id"`
	Workspace string `json:"workspaceId"`
	SessionID string `json:"sessionId"`
}

func attachmentResource(r proxyAttachment) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: r.ID, Kind: "emulator_proxy_attachment", OwnerScope: "manual", OwnerID: r.SessionID, DeviceID: r.Device.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"routeId": r.Route.RouteID, "generation": r.Generation, "deviceIdentity": r.Device.PlatformIdentityRef, "deviceConfigurationOwned": false}}
}

func (n *Netplane) attachmentRecord(ctx context.Context, s Session) (r proxyAttachment, revision int64, err error) {
	if s.Capture.Facts.ProxyAttachmentID == "" {
		return r, 0, errors.New("EMULATOR_PROXY_ATTACHMENT_REQUIRED")
	}
	revision, err = n.DB.GetInWorkspace(ctx, "proxy_attachment", s.Capture.Facts.ProxyAttachmentID, s.WorkspaceID, &r)
	if err == nil && (r.ID != s.Capture.Facts.ProxyAttachmentID || r.Workspace != s.WorkspaceID || r.SessionID != s.SessionID || r.Device.DeviceID != s.DeviceID || r.Device.Platform != "harmony" || r.Device.Kind != "simulator") {
		err = errors.New("EMULATOR_PROXY_ATTACHMENT_OWNER_CHANGED")
	}
	return
}

func (n *Netplane) attachmentRoute(ctx context.Context, s Session) (contracts.ProxyRoute, error) {
	if n.Routes == nil {
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	r, err := n.Routes.GetReady(ctx, s.WorkspaceID, s.RouteID, s.DeviceID)
	if err == nil && (r.SessionID != s.SessionID || r.Platform != "harmony" || r.HostAddress != s.Address || r.EndpointID != "" || r.CarrierID != "") {
		err = errors.New("EMULATOR_PROXY_ROUTE_CHANGED")
	}
	return r, err
}

func (n *Netplane) prepareProxyAttachment(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) (Session, error) {
	if scope.Requested.Kind != "connection" || len(scope.ServiceIDs) != 0 {
		return s, errors.New("EMULATOR_PROXY_CONNECTION_SCOPE_REQUIRED")
	}
	if s.Capture.Facts.NativeCaptureID != "" {
		return s, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
	}
	route, err := n.attachmentRoute(ctx, s)
	if err != nil {
		return s, err
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, s) {
		n.mu.Unlock()
		return s, errors.New("EMULATOR_PROXY_SESSION_CHANGED")
	}
	var r proxyAttachment
	var revision int64
	create := s.Capture.Facts.ProxyAttachmentID == ""
	if !create {
		r, revision, err = n.attachmentRecord(ctx, s)
		if err != nil || r.State == "closed" {
			n.mu.Unlock()
			return s, errors.Join(err, errors.New("EMULATOR_PROXY_ATTACHMENT_RETIRED"))
		}
		if r.ScopeHash == captureHash(scope) && r.Generation == s.Generation && captureHash(r.Route) == captureHash(route) {
			n.mu.Unlock()
			return n.verifyProxyAttachment(ctx, s)
		}
		if s.Capture.State != "ready" && s.Capture.State != "active" && s.Capture.State != "authorization_required" {
			n.mu.Unlock()
			return s, errors.New("NETWORK_CAPTURE_RECONCILIATION_REQUIRED")
		}
	} else {
		r = proxyAttachment{ID: store.ID("proxy_attachment"), Workspace: s.WorkspaceID, SessionID: s.SessionID}
	}
	var owner proxyAttachmentOwner
	or, ownerErr := n.DB.Get(ctx, "proxy_attachment_owner", d.DeviceID, &owner)
	if ownerErr != nil && !errors.Is(ownerErr, store.ErrNotFound) {
		n.mu.Unlock()
		return s, ownerErr
	}
	if owner.ID != "" && (owner.ID != r.ID || owner.Workspace != s.WorkspaceID || owner.SessionID != s.SessionID) {
		n.mu.Unlock()
		return s, errors.New("EMULATOR_PROXY_DEVICE_OCCUPIED")
	}
	// The ordinary device admission excludes a still-owned native VPN plan.
	guards, err := n.captureAdmissionLocked(ctx, s)
	if err != nil {
		n.mu.Unlock()
		return s, err
	}
	var current Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err != nil || !sameSession(current, s) {
		n.mu.Unlock()
		return s, store.ErrConflict
	}
	if s.Capture.Scope.Authority.Kind == "manual" && scope.Authority.Kind == "definition" {
		s.Handover.ManualOwner, s.Handover.ManualCapture = s.Owner, s.Capture
	}
	r.Generation, r.Device, r.Route, r.ScopeHash = s.Generation, d, route, captureHash(scope)
	r.PreparedAt, r.State, r.FlowID, r.BindingID, r.RunID, r.AttemptID = store.Now(), "prepared", "", "", "", ""
	c := contracts.NetworkSessionCapture{State: "authorization_required", Scope: scope, ScopeHash: r.ScopeHash, CreatedAt: r.PreparedAt, UpdatedAt: r.PreparedAt, Facts: contracts.NetworkCaptureFacts{Platform: "harmony", SourceStrength: "route-only", Permission: "required", ProxyAttachmentID: r.ID, EvidenceRefs: []string{}, ResourceIDs: []string{r.ID}}}
	s.Capture = c
	owner = proxyAttachmentOwner{ID: r.ID, Workspace: s.WorkspaceID, SessionID: s.SessionID}
	od := store.Doc{Kind: "proxy_attachment_owner", ID: d.DeviceID, Value: owner, CreateOnly: errors.Is(ownerErr, store.ErrNotFound)}
	if !od.CreateOnly {
		od.Expected = &or
	}
	rd := store.Doc{Kind: "proxy_attachment", ID: r.ID, Workspace: s.WorkspaceID, Value: r, CreateOnly: create}
	closure := attachmentResource(r)
	cd := store.Doc{Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Value: closure, CreateOnly: create}
	if !create {
		rd.Expected = &revision
		var old contracts.ResourceClosure
		cr, e := n.DB.GetInWorkspace(ctx, "closure", r.ID, s.WorkspaceID, &old)
		if e != nil || old.Status != "pending" || old.Kind != closure.Kind || old.OwnerID != s.SessionID {
			n.mu.Unlock()
			return s, errors.New("EMULATOR_PROXY_RESOURCE_CHANGED")
		}
		cd.Expected = &cr
	}
	err = n.DB.Batch(ctx, append(guards, captureDeviceGuard(d), od, rd, cd, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sr, Value: s}), "network.proxy_attachment_prepared", r.ID, map[string]any{"sessionId": s.SessionID, "routeId": route.RouteID, "sourceStrength": "route-only", "deviceConfigurationOwned": false})
	if err == nil {
		l.session = s
	}
	n.mu.Unlock()
	return s, err
}

func attachmentGrant(s Session, r proxyAttachment) bool {
	c := s.Capture
	return r.State != "closed" && r.Generation == s.Generation && r.ScopeHash == c.ScopeHash && c.ScopeHash != "" && captureHash(c.Scope) == c.ScopeHash && c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash && c.Grant.ApprovedBy == sessionPrincipal(s) && c.Scope.Requested.Kind == "connection" && c.Scope.WorkspaceID == s.WorkspaceID && c.Scope.SessionID == s.SessionID && c.Scope.DeviceID == s.DeviceID && c.Scope.DeviceIdentity == r.Device.PlatformIdentityRef && c.Scope.BootIdentity == r.Device.BootIdentity && c.Scope.ConnectionGeneration == r.Device.ConnectionGeneration
}

// These facts belong to admission, independently of a caller's earlier route
// probe. Return exact revisions so the journal transition cannot publish over
// a concurrent route, device, resource or owner change.
func (n *Netplane) attachmentGuardsLocked(ctx context.Context, s Session, r proxyAttachment) ([]store.Doc, error) {
	var route contracts.ProxyRoute
	rr, err := n.DB.GetInWorkspace(ctx, "proxy_route", r.Route.RouteID, s.WorkspaceID, &route)
	if err != nil || captureHash(route) != captureHash(r.Route) || route.State != "ready" || route.ProofRef == "" || route.SessionID != s.SessionID || route.DeviceID != s.DeviceID || route.HostAddress != s.Address {
		return nil, errors.New("EMULATOR_PROXY_ROUTE_CHANGED")
	}
	var owner proxyAttachmentOwner
	or, err := n.DB.Get(ctx, "proxy_attachment_owner", s.DeviceID, &owner)
	if err != nil || owner.ID != r.ID || owner.Workspace != s.WorkspaceID || owner.SessionID != s.SessionID {
		return nil, errors.New("EMULATOR_PROXY_DEVICE_OWNER_CHANGED")
	}
	var d contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil || d.PlatformIdentityRef != r.Device.PlatformIdentityRef || d.BootIdentity != r.Device.BootIdentity || d.ConnectionGeneration != r.Device.ConnectionGeneration || d.Presence.Status != "present" || d.Fenced {
		return nil, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	docs := []store.Doc{{Kind: "proxy_route", ID: route.RouteID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &rr}, {Kind: "proxy_attachment_owner", ID: s.DeviceID, ReadOnly: true, Expected: &or}, captureDeviceGuard(d)}
	for _, want := range []contracts.ResourceClosure{attachmentResource(r), {ResourceID: route.ResourceID, Kind: "proxy_route", OwnerScope: "manual", OwnerID: s.SessionID, DeviceID: s.DeviceID}} {
		var actual contracts.ResourceClosure
		cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, s.WorkspaceID, &actual)
		if err != nil || actual.Status != "pending" || actual.Kind != want.Kind || actual.OwnerScope != want.OwnerScope || actual.OwnerID != want.OwnerID || actual.DeviceID != want.DeviceID {
			return nil, errors.New("EMULATOR_PROXY_RESOURCE_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: want.ResourceID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &cr})
	}
	return docs, nil
}

func (n *Netplane) verifyProxyAttachment(ctx context.Context, s Session) (Session, error) {
	r, revision, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return s, err
	}
	route, err := n.attachmentRoute(ctx, s)
	if err != nil || captureHash(route) != captureHash(r.Route) || r.Generation != s.Generation || r.State == "closed" {
		return s, errors.Join(err, errors.New("EMULATOR_PROXY_ATTACHMENT_CHANGED"))
	}
	var d contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	if d.PlatformIdentityRef != r.Device.PlatformIdentityRef || d.BootIdentity != r.Device.BootIdentity || d.ConnectionGeneration != r.Device.ConnectionGeneration || d.Presence.Status != "present" || d.Fenced {
		return s, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	c := s.Capture
	c.State, c.Facts.Permission, c.Facts.ProxyVerified = "authorization_required", "required", false
	c.Facts.SourceStrength, c.Facts.RestoreVerified = "route-only", false
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	c.Facts.ErrorCode = "EMULATOR_PROXY_TRAFFIC_REQUIRED"
	if attachmentGrant(s, r) {
		// Ready admits the approved, live listener. It does not assert that
		// the emulator has sent traffic or that HTTPS trust is installed.
		c.State, c.Facts.Permission, c.Facts.ErrorCode = "ready", "granted", ""
		c.Facts.EvidenceRefs = []string{"proxy-route:" + r.Route.RouteID + ":" + r.Route.ProofRef}
		if r.FlowID == "" {
			flows, e := n.storedFlows(ctx, s.WorkspaceID, s.BindingID)
			if e != nil {
				return s, e
			}
			for _, f := range flows {
				observed, e := attachmentFlowObserved(s, r, f)
				if e != nil {
					return s, e
				}
				if observed {
					r.FlowID = f.FlowID
					break
				}
			}
		}
		if r.FlowID != "" {
			c.State, c.Facts.ProxyVerified, c.Facts.ErrorCode = "ready", true, ""
			c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "connection"}
			c.Facts.EvidenceRefs = []string{"proxy-route:" + r.Route.RouteID + ":" + r.Route.ProofRef, "proxy-traffic-flow:" + r.FlowID}
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	l := n.listeners[s.SessionID]
	if err != nil || !sameSession(current, s) || !listenerLive(l) || !sameSession(l.session, s) {
		return s, store.ErrConflict
	}
	c.UpdatedAt = store.Now()
	s.Capture = c
	guards, err := n.attachmentGuardsLocked(ctx, s, r)
	if err != nil {
		return current, err
	}
	if err = n.DB.Batch(ctx, append(guards, store.Doc{Kind: "proxy_attachment", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, Value: r}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sr, Value: s}), "network.proxy_attachment_verified", r.ID, map[string]any{"flowId": r.FlowID, "sourceStrength": "route-only", "proxyVerified": c.Facts.ProxyVerified}); err == nil {
		l.session = s
	}
	return s, err
}

// A current approval and live route/listener admit the first ordinary App
// request. Traffic observation remains a separate fact and is never a probe.
func (n *Netplane) attachmentAdmissionLocked(ctx context.Context, s Session) error {
	l := n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, s) {
		return errors.New("EMULATOR_PROXY_SESSION_CHANGED")
	}
	r, _, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return err
	}
	if !attachmentGrant(s, r) {
		return errors.New("EMULATOR_PROXY_RUN_SCOPE_CHANGED")
	}
	_, err = n.attachmentGuardsLocked(ctx, s, r)
	return err
}

func attachmentFlowObserved(s Session, r proxyAttachment, f contracts.Flow) (bool, error) {
	prepared, err := time.Parse(time.RFC3339Nano, r.PreparedAt)
	if err != nil {
		return false, err
	}
	approved, err := time.Parse(time.RFC3339Nano, s.Capture.Grant.ApprovedAt)
	if err != nil {
		return false, err
	}
	if approved.After(prepared) {
		prepared = approved
	}
	at, err := time.Parse(time.RFC3339Nano, f.At)
	if err != nil {
		return false, err
	}
	return !at.Before(prepared) && f.SessionID == s.SessionID && f.DeviceID == s.DeviceID && f.Lifecycle == "closed" && f.RequestComplete && !f.Incomplete && !f.Truncated && f.Error == "" && f.Status != 0 && f.ExchangeRef != "", nil
}

// This reads an exact binding and first-publication interval. A later request,
// an earlier primer, or another attempt cannot establish this window's coverage.
// Responses of members that began inside the window may finish after it closes.
func (n *Netplane) attachmentWindowFlow(ctx context.Context, s Session, r proxyAttachment, bindingID string, from, through int64) (string, error) {
	after := from
	for {
		changes, cursor, more, err := n.DB.NetworkFlowChanges(ctx, s.WorkspaceID, bindingID, after, 100)
		if err != nil {
			return "", err
		}
		for _, change := range changes {
			if change.StartedSequence <= from || change.StartedSequence > through {
				continue
			}
			var flow contracts.Flow
			if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
				return "", err
			}
			if flow.BindingID != bindingID {
				return "", errors.New("NETWORK_FACT_BINDING_MISMATCH")
			}
			observed, err := attachmentFlowObserved(s, r, flow)
			if err != nil {
				return "", err
			}
			if observed {
				return flow.FlowID, nil
			}
		}
		if !more {
			return "", nil
		}
		after = cursor
	}
}

// Host HTTP producers already publish directly into the binding's journal.
// Unlike native VPN capture there is no second producer transport to drain.
func (n *Netplane) syncProxyAttachment(ctx context.Context, workspace, bindingID string) (bool, error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return false, err
	}
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &s); err != nil {
		return false, err
	}
	if s.Capture.Facts.ProxyAttachmentID == "" {
		return false, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) || l.current == nil || l.current.Info.BindingID != bindingID || !n.proxyAttachmentBindingLocked(l, l.current) {
		return true, errors.New("EMULATOR_PROXY_ATTEMPT_OWNER_CHANGED")
	}
	r, revision, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return true, err
	}
	flows, err := n.storedFlows(ctx, workspace, bindingID)
	if err != nil {
		return true, err
	}
	for _, flow := range flows {
		observed, err := attachmentFlowObserved(s, r, flow)
		if err != nil {
			return true, err
		}
		if !observed {
			continue
		}
		if r.FlowID == flow.FlowID && s.Capture.Facts.ProxyVerified {
			return true, nil
		}
		r.FlowID = flow.FlowID
		s.Capture.Facts.ProxyVerified = true
		s.Capture.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "connection"}
		s.Capture.Facts.EvidenceRefs = []string{"proxy-route:" + r.Route.RouteID + ":" + r.Route.ProofRef, "proxy-traffic-flow:" + flow.FlowID}
		s.Capture.UpdatedAt = store.Now()
		var current Session
		sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &current)
		if err != nil || !sameSession(current, l.session) {
			return true, store.ErrConflict
		}
		guards, err := n.attachmentGuardsLocked(ctx, s, r)
		if err != nil {
			return true, err
		}
		err = n.DB.Batch(ctx, append(guards, store.Doc{Kind: "proxy_attachment", ID: r.ID, Workspace: workspace, Expected: &revision, Value: r}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Expected: &sr, Value: s}), "network.proxy_attachment_traffic_observed", r.ID, map[string]any{"bindingId": bindingID, "flowId": flow.FlowID, "proxyVerified": true, "sourceStrength": "route-only"})
		if err == nil {
			l.session = s
		}
		return true, err
	}
	return true, nil
}

// Called inside the same read snapshot as the query's capture-gap check.
// No flow is an undetermined window, never evidence that zero requests passed.
func (n *Netplane) proxyAttachmentWindowGap(ctx context.Context, workspace string, binding *runtimeBinding, from, through int64) (bool, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.Info.SessionID, workspace, &s); err != nil {
		return false, err
	}
	if s.Capture.Facts.ProxyAttachmentID == "" {
		return false, nil
	}
	r, _, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return false, err
	}
	if !attachmentGrant(s, r) || r.State != "attempt" || r.BindingID != binding.Info.BindingID || r.AttemptID != binding.Info.AttemptID || r.RunID != binding.Info.OwnerID {
		return false, errors.New("EMULATOR_PROXY_ATTEMPT_OWNER_CHANGED")
	}
	flowID, err := n.attachmentWindowFlow(ctx, s, r, binding.Info.BindingID, from, through)
	return flowID == "", err
}

// Called by the ordinary base listener with n.mu held. Selection happens once
// at TCP admission; existing connections keep their original boundConn.binding.
func (n *Netplane) proxyAttachmentBindingLocked(l *listener, b *runtimeBinding) bool {
	if n.shuttingDown || !listenerLive(l) || b == nil || l.current != b || !b.Info.Ready || b.Info.State != "active" || b.ctx.Err() != nil {
		return false
	}
	s := l.session
	r, _, err := n.attachmentRecord(context.Background(), s)
	if err != nil || !attachmentGrant(s, r) || r.State != "attempt" || r.BindingID != b.Info.BindingID || r.RunID != b.Info.OwnerID || r.AttemptID != b.Info.AttemptID || s.Owner.Kind != "run" || s.Owner.RunID != r.RunID || s.Capture.GrantedRunID != r.RunID || s.Owner.DefinitionHash != s.Capture.Scope.Authority.DefinitionHash || b.Info.SessionID != s.SessionID || b.Info.DeviceID != s.DeviceID || b.Info.OwnerScope != "run" {
		return false
	}
	e := l.endpoints[b.Info.AttemptID]
	if e == nil || e.closing || e.current != b || e.info.State != "active" || e.info.BindingID != b.Info.BindingID || e.info.EndpointID != b.Info.EndpointID || e.info.SessionID != s.SessionID || e.info.DeviceID != s.DeviceID || e.info.RunID != r.RunID || e.info.DefinitionHash != s.Owner.DefinitionHash {
		return false
	}
	ctx := context.Background()
	var attempt contracts.Attempt
	var run contracts.Run
	if _, err = n.attachmentGuardsLocked(ctx, s, r); err != nil {
		return false
	}
	for _, want := range []contracts.ResourceClosure{bindingResource(b.Info), endpointResource(e.info)} {
		var actual contracts.ResourceClosure
		if _, err = n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, s.WorkspaceID, &actual); err != nil || actual.Status != "pending" || actual.DeviceID != want.DeviceID || actual.Kind != want.Kind || actual.OwnerScope != want.OwnerScope || actual.OwnerID != want.OwnerID {
			return false
		}
	}
	if _, err = n.DB.GetInWorkspace(ctx, "attempt", b.Info.AttemptID, s.WorkspaceID, &attempt); err != nil || attempt.Lifecycle != "running" || attempt.RunID != r.RunID || attempt.DeviceID != s.DeviceID || attempt.DefinitionHash != s.Owner.DefinitionHash || attempt.SealedAt != "" {
		return false
	}
	if _, err = n.DB.GetInWorkspace(ctx, "run", r.RunID, s.WorkspaceID, &run); err != nil || run.WorkspaceID != s.WorkspaceID || run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, s.DeviceID) || !slices.Contains(run.DeviceIDs, s.DeviceID) || run.DefinitionHash != s.Owner.DefinitionHash {
		return false
	}
	return true
}

func (n *Netplane) switchProxyAttachment(ctx context.Context, s Session, binding *contracts.Binding) error {
	if binding != nil {
		if _, err := n.attachmentRoute(ctx, s); err != nil {
			return err
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	r, revision, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return err
	}
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) || r.State == "closed" {
		return errors.New("EMULATOR_PROXY_SESSION_CHANGED")
	}
	var current Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err != nil || !sameSession(current, s) {
		return store.ErrConflict
	}
	docs := []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &sr}}
	r.State, r.BindingID, r.RunID, r.AttemptID = "detached", "", "", ""
	if binding != nil {
		if !attachmentGrant(s, r) || s.Capture.State != "ready" || s.State != "paused" || s.Capture.Scope.Authority.Kind != "definition" || s.Owner.DefinitionHash != s.Capture.Scope.Authority.DefinitionHash || s.Owner.Kind != "run" || s.Owner.RunID != binding.OwnerID || s.Capture.GrantedRunID != binding.OwnerID || binding.OwnerScope != "run" || binding.SessionID != s.SessionID || binding.DeviceID != s.DeviceID || l.current == nil || l.current.Info.BindingID != binding.BindingID || !binding.Ready || binding.State != "active" {
			return errors.New("EMULATOR_PROXY_RUN_SCOPE_CHANGED")
		}
		e := l.endpoints[binding.AttemptID]
		if e == nil || e.closing || e.current != l.current || e.info.State != "active" || e.info.BindingID != binding.BindingID || e.info.EndpointID != binding.EndpointID || e.info.DefinitionHash != s.Owner.DefinitionHash {
			return errors.New("EMULATOR_PROXY_ENDPOINT_CHANGED")
		}
		guards, err := n.attachmentGuardsLocked(ctx, s, r)
		if err != nil {
			return err
		}
		docs = append(docs, guards...)
		var stored contracts.Binding
		br, err := n.DB.GetInWorkspace(ctx, "binding", binding.BindingID, s.WorkspaceID, &stored)
		if err != nil || captureHash(stored) != captureHash(*binding) {
			return errors.New("EMULATOR_PROXY_BINDING_CHANGED")
		}
		var endpoint contracts.NetworkAttemptEndpoint
		er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.info.EndpointID, s.WorkspaceID, &endpoint)
		if err != nil || captureHash(endpoint) != captureHash(e.info) {
			return errors.New("EMULATOR_PROXY_ENDPOINT_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &br}, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &er})
		for _, want := range []contracts.ResourceClosure{bindingResource(*binding), endpointResource(endpoint)} {
			var actual contracts.ResourceClosure
			cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, s.WorkspaceID, &actual)
			if err != nil || actual.Status != "pending" || actual.DeviceID != want.DeviceID || actual.Kind != want.Kind || actual.OwnerScope != want.OwnerScope || actual.OwnerID != want.OwnerID {
				return errors.New("EMULATOR_PROXY_ATTEMPT_RESOURCE_CHANGED")
			}
			docs = append(docs, store.Doc{Kind: "closure", ID: want.ResourceID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &cr})
		}
		var run contracts.Run
		rr, err := n.DB.GetInWorkspace(ctx, "run", binding.OwnerID, s.WorkspaceID, &run)
		if err != nil || run.WorkspaceID != s.WorkspaceID || run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, s.DeviceID) || !slices.Contains(run.DeviceIDs, s.DeviceID) || run.DefinitionHash != s.Owner.DefinitionHash {
			return errors.New("EMULATOR_PROXY_RUN_SCOPE_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "run", ID: run.RunID, Workspace: s.WorkspaceID, ReadOnly: true, Expected: &rr})
		r.State, r.BindingID, r.RunID, r.AttemptID = "attempt", binding.BindingID, binding.OwnerID, binding.AttemptID
	}
	return n.DB.Batch(ctx, append(docs, store.Doc{Kind: "proxy_attachment", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, Value: r}), "network.proxy_attachment_"+r.State, r.ID, map[string]any{"bindingId": r.BindingID, "runId": r.RunID, "attemptId": r.AttemptID, "sourceStrength": "route-only"})
}

func (n *Netplane) closeProxyAttachment(ctx context.Context, s Session) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	r, revision, err := n.attachmentRecord(ctx, s)
	if err != nil || r.State == "closed" {
		return err
	}
	if r.State == "attempt" {
		return errors.New("EMULATOR_PROXY_ATTEMPT_NOT_RETIRED")
	}
	var owner proxyAttachmentOwner
	or, err := n.DB.Get(ctx, "proxy_attachment_owner", s.DeviceID, &owner)
	if err != nil || owner.ID != r.ID || owner.Workspace != s.WorkspaceID || owner.SessionID != s.SessionID {
		return errors.New("EMULATOR_PROXY_DEVICE_OWNER_CHANGED")
	}
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.ID, s.WorkspaceID, &closure)
	want := attachmentResource(r)
	if err != nil || closure.Kind != want.Kind || closure.OwnerID != s.SessionID || closure.Status != "pending" {
		return errors.New("EMULATOR_PROXY_RESOURCE_CHANGED")
	}
	r.State, r.ProofRef = "closed", "engine-proxy-attachment-retired:"+r.ID
	closure.Status, closure.ProofRef = "closed", r.ProofRef
	return n.DB.Batch(ctx, []store.Doc{{Kind: "proxy_attachment", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, Value: r}, {Kind: "proxy_attachment_owner", ID: s.DeviceID, Expected: &or, Value: proxyAttachmentOwner{}}, {Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Expected: &cr, Value: closure}}, "network.proxy_attachment_closed", r.ID, map[string]any{"deviceConfigurationOwned": false, "restoreVerified": false, "manualProxyDisableRequired": true})
}

func emulatorProxySteps(address string) []string {
	return []string{
		"Record the current emulator proxy setting before changing it.",
		fmt.Sprintf("In the official HarmonyOS emulator toolbar, open More > Network proxy, select manual HTTP proxy and configure %s. This may affect every App in this emulator; it does not provide App process attribution.", address),
		"Approve this capture scope in Studio, then start the ordinary Run. Keep the original App URL, Host and request headers. Its normal App requests supply traffic evidence; a ready listener alone does not prove capture, and a window without actual traffic evidence remains undetermined.",
		"For HTTPS, use this host capture CA through the platform's certificate settings. If its hash is unchanged and trust was already established, reuse that trust; changing workspace or capture window does not require reinstalling the CA. Successful HTTP capture does not verify CA trust, App TLS acceptance or certificate pinning.",
		"Before closing this proxy listener, manually disable the emulator proxy or restore the setting you recorded. Engine close retires Engine capture resources only; it does not restore or verify the user-owned emulator setting.",
		"Official emulator toolbar: https://developer.huawei.com/consumer/cn/doc/harmonyos-guides-v5/ide-emulator-toolbar-V5",
	}
}

func (n *Netplane) proxyAttachmentMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	r, _, err := n.attachmentRecord(ctx, s)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	guide := "<!doctype html><meta charset=utf-8><title>HarmonyOS emulator HTTP proxy</title><ol>"
	for _, step := range emulatorProxySteps(r.Route.ProxyAddress) {
		guide += "<li>" + html.EscapeString(step) + "</li>"
	}
	guide += "</ol>"
	return contracts.NetworkCaptureMaterials{Platform: "harmony", CaDer: base64.StdEncoding.EncodeToString(ca.Cert.Raw), GuideHtml: guide, Sha256: map[string]string{"ca.cer": digest.Hash(ca.Cert.Raw), "guide.html": digest.Hash([]byte(guide))}, ProfileSigned: false, Installed: false, TrustVerified: false}, nil
}
