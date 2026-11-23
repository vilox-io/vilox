package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/netip"
	"net/url"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// The attachment owns a route's future accepted sockets, never an App policy.
// Its consumer is retired before its closure can authorize another source.
type hostRouteCapture struct {
	ID                 string                    `json:"id"`
	WorkspaceID        string                    `json:"workspaceId"`
	SessionID          string                    `json:"sessionId"`
	PreparedGeneration string                    `json:"preparedGeneration"`
	ScopeHash          string                    `json:"scopeHash"`
	Selection          devicehostroute.Selection `json:"selection"`
	State              string                    `json:"state"`
	ProofRef           string                    `json:"proofRef,omitempty"`
	LeaseID            string                    `json:"leaseId,omitempty"`
	RunID              string                    `json:"runId,omitempty"`
	AttemptID          string                    `json:"attemptId,omitempty"`
	BindingID          string                    `json:"bindingId,omitempty"`
}

func hostRouteResource(r hostRouteCapture) contracts.ResourceClosure {
	c := contracts.ResourceClosure{ResourceID: r.ID, Kind: "host_route_capture", OwnerScope: "manual", OwnerID: r.SessionID, DeviceID: r.Selection.Route.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"routeId": r.Selection.Route.RouteID, "ownerHash": r.Selection.OwnerHash, "sourceStrength": "route-only"}}
	if r.AttemptID != "" {
		c.OwnerScope, c.OwnerID, c.RequiredForVerdict = "attempt", r.AttemptID, true
	}
	return c
}
func isHostRouteCapture(s Session) bool {
	return s.Capture.Scope.Requested.Kind == "host-route" || s.Capture.Facts.HostRouteAttachmentID != ""
}

func (n *Netplane) hostRouteRecord(ctx context.Context, s Session) (r hostRouteCapture, revision int64, err error) {
	if !isHostRouteCapture(s) || s.Capture.Facts.HostRouteAttachmentID == "" {
		return r, 0, errors.New("HOST_ROUTE_CAPTURE_ATTACHMENT_REQUIRED")
	}
	revision, err = n.DB.GetInWorkspace(ctx, "host_route_capture", s.Capture.Facts.HostRouteAttachmentID, s.WorkspaceID, &r)
	if err == nil && (r.ID != s.Capture.Facts.HostRouteAttachmentID || r.WorkspaceID != s.WorkspaceID || r.SessionID != s.SessionID || r.ScopeHash != s.Capture.ScopeHash || r.Selection.Route.RouteID != s.Capture.Scope.Requested.HostRouteID || r.Selection.Route.RouteID != s.Capture.Facts.HostRouteID || r.Selection.Route.DeviceID != s.DeviceID) {
		err = errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	return
}

func (n *Netplane) hostRouteCaptureMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	r, _, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("HOST_ROUTE_CAPTURE_SESSION_CHANGED")
	}
	if !bytes.Equal(ca.Cert.Raw, l.CA.Cert.Raw) {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("HOST_ROUTE_CAPTURE_LISTENER_CA_CHANGED")
	}
	// Export the public certificate from the exact TLS issuer in this listener.
	// Reading materials neither creates a CA nor installs or trusts it anywhere.
	der := slices.Clone(l.CA.Cert.Raw)
	n.mu.Unlock()
	caHash := digest.Hash(der)
	guide := fmt.Sprintf("<!doctype html><meta charset=utf-8><title>Owned host-route capture CA</title><p>Session %s · route %s</p><p>Original device origin %s · upstream origin %s</p><p>CA SHA-256: %s</p><p>This is the public host CA used by this session's TLS listener, reused across workspaces and capture windows. If its hash is unchanged and trust was already established, reuse that trust; changing workspace or capture window does not require reinstalling the CA. No certificate installation or system trust has been performed or verified by this materials request. Target-App HTTPS acceptance requires a real request through this exact route and binding; possession of this CA does not prove acceptance or bypass certificate pinning.</p><p>Capture covers new connections to this owned reverse route only. Its source strength remains route-only and does not identify an App process. Keep the original App URL, Host, headers, DNS and destination port.</p>", html.EscapeString(s.SessionID), html.EscapeString(r.Selection.Route.RouteID), html.EscapeString(r.Selection.Route.DeviceOrigin), html.EscapeString(r.Selection.Route.HostOrigin), caHash)
	return contracts.NetworkCaptureMaterials{Platform: r.Selection.Route.Platform, CaDer: base64.StdEncoding.EncodeToString(der), GuideHtml: guide, Sha256: map[string]string{"ca.cer": caHash, "guide.html": digest.Hash([]byte(guide))}, ProfileSigned: false, Installed: false, TrustVerified: false}, nil
}

func (n *Netplane) hostRouteProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	r, revision, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return nil, err
	}
	var c contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.ID, s.WorkspaceID, &c)
	want := hostRouteResource(r)
	if err != nil || r.State != "closed" || r.ProofRef == "" || c.Kind != want.Kind || c.OwnerScope != want.OwnerScope || c.OwnerID != want.OwnerID || c.DeviceID != want.DeviceID || c.Status != "closed" || c.ProofRef != r.ProofRef {
		return nil, errors.Join(errors.New("HOST_ROUTE_CAPTURE_CLOSURE_REQUIRED"), err)
	}
	return []store.Doc{{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
func (n *Netplane) prepareHostRouteCapture(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) (Session, error) {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	if n.HostRoutes == nil {
		return s, errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	selected, err := n.HostRoutes.SelectCapture(ctx, s.WorkspaceID, scope.Requested.HostRouteID, d)
	if err != nil {
		return s, err
	}
	deviceOrigin, err := url.Parse(selected.Route.DeviceOrigin)
	if err != nil || deviceOrigin.Scheme != "http" && deviceOrigin.Scheme != "https" {
		return s, errors.New("HOST_ROUTE_CAPTURE_TRANSPORT_UNCONFIRMED")
	}
	if d.Platform == "harmony" && deviceOrigin.Scheme == "https" {
		if _, _, err = n.harmonyVMCertificatePreparation(ctx, s.WorkspaceID, d); err != nil {
			return s, err
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, s) || s.Owner.Kind != "manual" {
		return s, errors.New("HOST_ROUTE_CAPTURE_SESSION_CHANGED")
	}
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err != nil || !sameSession(current, s) {
		return s, errors.Join(store.ErrConflict, err)
	}
	guards := n.HostRoutes.CaptureGuards(selected)
	if s.Capture.ScopeHash != "" {
		proof, e := n.captureProofLocked(ctx, s)
		if e != nil {
			return s, e
		}
		guards = append(guards, proof...)
	}
	now := store.Now()
	r := hostRouteCapture{ID: store.ID("host_route_capture"), WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, PreparedGeneration: s.Generation, ScopeHash: captureHash(scope), Selection: selected, State: "planned"}
	previousDefinition := s.Handover.DefinitionCapture
	s.Capture = contracts.NetworkSessionCapture{State: "authorization_required", Scope: scope, ScopeHash: r.ScopeHash, CreatedAt: now, UpdatedAt: now, Facts: contracts.NetworkCaptureFacts{Platform: d.Platform, SourceStrength: "route-only", Permission: "required", HostRouteID: selected.Route.RouteID, HostRouteAttachmentID: r.ID, HostRouteTransport: deviceOrigin.Scheme, ResourceIDs: []string{r.ID}, EvidenceRefs: []string{selected.Route.ProofRef}}}
	if scope.Authority.Kind == "definition" && previousDefinition.ScopeHash == r.ScopeHash && previousDefinition.Grant.ScopeHash == r.ScopeHash && captureHash(previousDefinition.Grant.Scope) == r.ScopeHash && previousDefinition.Grant.ApprovedBy == sessionPrincipal(s) {
		var prior hostRouteCapture
		if _, e := n.DB.GetInWorkspace(ctx, "host_route_capture", previousDefinition.Facts.HostRouteAttachmentID, s.WorkspaceID, &prior); e == nil && prior.State == "closed" && prior.Selection.OwnerHash == r.Selection.OwnerHash {
			s.Capture.Grant = previousDefinition.Grant
			s.Capture.State = "ready"
			s.Capture.Facts.Permission = "granted"
		}
	}
	docs := append(guards, store.Doc{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, CreateOnly: true}, store.Doc{Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Value: hostRouteResource(r), CreateOnly: true}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: &revision})
	if l.current == nil {
		return s, errors.New("HOST_ROUTE_CAPTURE_BINDING_UNAVAILABLE")
	}
	docs = append(docs, captureRootSourceDoc(s, l.current.Info, r.ID, r.PreparedGeneration, store.NetworkSourceHostRoute))
	if err = n.DB.Batch(ctx, docs, "network.host_route_capture_prepared", r.ID, map[string]any{"routeId": selected.Route.RouteID, "ownerHash": selected.OwnerHash, "attached": false}); err == nil {
		l.session = s
	}
	return s, err
}

// Product approval and actual attachment are separate durable transitions.
func (n *Netplane) activateHostRouteCapture(ctx context.Context, s Session) (Session, error) {
	if s.Capture.Scope.Authority.Kind == "definition" {
		return n.readyHostRouteDefinition(ctx, s)
	}
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	r, revision, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if n.HostRoutes == nil {
		return s, errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	if !hostRouteGranted(s) {
		return s, errors.New("NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED")
	}
	if r.State != "planned" && r.State != "attaching" && r.State != "active" {
		return s, errors.New("HOST_ROUTE_CAPTURE_RECONCILIATION_REQUIRED")
	}
	n.mu.Lock()
	var latest Session
	_, err = n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &latest)
	l := n.listeners[s.SessionID]
	if err == nil && (n.shuttingDown || !listenerLive(l) || !sameSession(latest, s) || !sameSession(l.session, s) || s.State != "active" || s.Owner.Kind != "manual") {
		err = errors.New("HOST_ROUTE_CAPTURE_SESSION_CHANGED")
	}
	if err == nil {
		r.State = "attaching"
		docs := append(n.HostRoutes.CaptureGuards(r.Selection), store.Doc{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, Expected: &revision})
		err = n.DB.Batch(ctx, docs, "network.host_route_capture_attach_intent", r.ID, nil)
	}
	n.mu.Unlock()
	if err != nil {
		return s, err
	}
	owner := r
	if err = n.HostRoutes.AttachLeasedCapture(ctx, owner.Selection, owner.LeaseID, owner.ID, func(conn devicehostroute.CaptureConnection) (devicehostroute.CaptureStream, error) {
		return n.acceptHostRouteCapture(owner, conn)
	}); err != nil {
		return s, err
	}
	n.mu.Lock()
	currentRev, readErr := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &latest)
	recordRev, recordErr := n.DB.GetInWorkspace(ctx, "host_route_capture", r.ID, s.WorkspaceID, &r)
	if readErr != nil || recordErr != nil || !sameSession(latest, s) || r.State != "attaching" {
		n.mu.Unlock()
		cleanup := n.detachHostRouteAfterFailure(ctx, owner)
		return s, errors.Join(store.ErrConflict, readErr, recordErr, cleanup)
	}
	r.State = "active"
	s.Capture.State = "active"
	s.Capture.Facts.Permission = "granted"
	s.Capture.Facts.ConfiguredScope = s.Capture.Scope.Requested
	s.Capture.Facts.ProxyVerified = false
	s.Capture.Facts.TrafficVerified = false
	s.Capture.Facts.ErrorCode = ""
	s.Capture.UpdatedAt = store.Now()
	docs := append(n.HostRoutes.CaptureGuards(owner.Selection), store.Doc{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, Expected: &recordRev}, store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: &currentRev})
	err = n.DB.Batch(ctx, docs, "network.host_route_capture_attached", r.ID, map[string]any{"routeId": r.Selection.Route.RouteID, "newConnectionsOnly": true, "sourceStrength": "route-only"})
	if err == nil {
		l.session = s
	}
	n.mu.Unlock()
	if err != nil {
		err = errors.Join(err, n.detachHostRouteAfterFailure(ctx, owner))
	}
	return s, err
}
func (n *Netplane) detachHostRouteAfterFailure(ctx context.Context, owner hostRouteCapture) error {
	cleanup, cancel := capturePersistence(ctx)
	defer cancel()
	return n.HostRoutes.DetachCapture(cleanup, owner.Selection, owner.ID)
}

func hostRouteGranted(s Session) bool {
	c := s.Capture
	authority := c.Scope.Authority.Kind == "manual" && c.Scope.Authority.PrincipalID == sessionPrincipal(s) || c.Scope.Authority.Kind == "definition" && c.Scope.Authority.DefinitionHash != "" && (s.Owner.Kind == "manual" || s.Owner.DefinitionHash == c.Scope.Authority.DefinitionHash)
	return authority && c.ScopeHash != "" && c.ScopeHash == captureHash(c.Scope) && c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash && c.Grant.ApprovedBy == sessionPrincipal(s)
}
func (n *Netplane) readyHostRouteDefinition(ctx context.Context, s Session) (Session, error) {
	if !hostRouteGranted(s) || s.Owner.Kind != "manual" {
		return s, errors.New("NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED")
	}
	r, _, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return s, err
	}
	var d contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	selected, err := n.HostRoutes.SelectCapture(ctx, s.WorkspaceID, r.Selection.Route.RouteID, d)
	if err != nil {
		return s, err
	}
	if selected.OwnerHash != r.Selection.OwnerHash {
		return s, errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
	}
	if r.State != "planned" && r.State != "closed" {
		return s, errors.New("HOST_ROUTE_CAPTURE_RECONCILIATION_REQUIRED")
	}
	next := s
	next.Capture.State = "ready"
	next.Capture.Facts.Permission = "granted"
	next.Capture.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	next.Capture.Facts.TrafficVerified = false
	next.Handover.ManualOwner = s.Owner
	next.Handover.DefinitionCapture = next.Capture
	return n.saveCaptureTransition(ctx, s, next, "network.host_route_definition_ready")
}
func (n *Netplane) verifyHostRouteCapture(ctx context.Context, s Session) (Session, error) {
	if s.Capture.Scope.Authority.Kind == "definition" && s.Owner.Kind == "manual" {
		return n.readyHostRouteDefinition(ctx, s)
	}
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	r, _, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return s, err
	}
	if r.State == "planned" && !hostRouteGranted(s) {
		return s, nil
	}
	if r.State != "active" || !hostRouteGranted(s) {
		return s, errors.New("HOST_ROUTE_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if n.HostRoutes == nil {
		return s, errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	if err = n.HostRoutes.CaptureAttached(ctx, r.Selection, r.ID); err != nil {
		return s, err
	}
	c := s.Capture
	c.Facts.ProxyVerified = false
	c.Facts.TrafficVerified = false
	var after, high int64
	for {
		rows, h, more, e := n.DB.NetworkRows(ctx, "flow", s.WorkspaceID, "binding", s.BindingID, after, high, 100, true, nil)
		if e != nil {
			return s, e
		}
		high = h
		for _, row := range rows {
			var f contracts.NetworkFlowSummary
			if e = json.Unmarshal(row.Body, &f); e != nil {
				return s, e
			}
			source := f.HostRouteSource
			if f.SessionID == s.SessionID && f.BindingID == s.BindingID && f.DeviceID == s.DeviceID && source != nil && source.RouteID == r.Selection.Route.RouteID && source.AttachmentID == r.ID && source.ConnectionID != "" && source.SourceStrength == "route-only" {
				c.Facts.TrafficVerified = true
				ref := "flow:" + f.FlowID
				if !slices.Contains(c.Facts.EvidenceRefs, ref) {
					c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, ref)
				}
				break
			}
		}
		if c.Facts.TrafficVerified || !more {
			break
		}
		after = rows[len(rows)-1].Sequence
	}
	return n.saveSessionCapture(ctx, s, c, "network.host_route_capture_verified")
}

// Accept is called while the route owner holds admission. Holding n.mu freezes
// the current binding before an Apply can replace it; no accepted raw stream
// can migrate from passthrough or from a previous binding.
func (n *Netplane) acceptHostRouteCapture(owner hostRouteCapture, in devicehostroute.CaptureConnection) (result devicehostroute.CaptureStream, resultErr error) {
	ctx, cancel := capturePersistence(context.Background())
	defer cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	var s Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", owner.SessionID, owner.WorkspaceID, &s)
	l := n.listeners[owner.SessionID]
	var r hostRouteCapture
	rr, recordErr := n.DB.GetInWorkspace(ctx, "host_route_capture", owner.ID, owner.WorkspaceID, &r)
	if err != nil || recordErr != nil {
		return devicehostroute.CaptureStream{}, errors.Join(err, recordErr)
	}
	if n.shuttingDown || !listenerLive(l) || len(l.conns) >= 128 || !sameSession(s, l.session) || (owner.RunID == "" && s.State != "active" || owner.RunID != "" && s.State != "paused") || !hostRouteGranted(s) || s.Capture.Facts.HostRouteAttachmentID != owner.ID || r.SessionID != owner.SessionID || r.RunID != owner.RunID || r.AttemptID != owner.AttemptID || r.BindingID != owner.BindingID || r.ScopeHash != owner.ScopeHash || r.Selection.OwnerHash != in.OwnerHash || in.AttachmentID != owner.ID || in.Route.RouteID != owner.Selection.Route.RouteID || r.State != "attaching" && r.State != "active" {
		return devicehostroute.CaptureStream{}, errors.New("HOST_ROUTE_CAPTURE_ADMISSION_CHANGED")
	}
	b := l.current
	if b == nil || !b.Info.Ready || owner.RunID == "" && (b.Info.OwnerScope != "manual" || b.Info.OwnerID != s.SessionID) || owner.RunID != "" && (b.Info.OwnerScope != "run" || b.Info.OwnerID != owner.RunID || b.Info.AttemptID != owner.AttemptID || b.Info.BindingID != owner.BindingID) || !b.enter() {
		return devicehostroute.CaptureStream{}, errors.New("HOST_ROUTE_CAPTURE_BINDING_UNAVAILABLE")
	}
	var binding contracts.Binding
	br, err := n.DB.GetInWorkspace(ctx, "binding", b.Info.BindingID, owner.WorkspaceID, &binding)
	if err != nil || captureHash(binding) != captureHash(b.Info) {
		b.Active.Add(-1)
		return devicehostroute.CaptureStream{}, errors.Join(errors.New("HOST_ROUTE_CAPTURE_BINDING_CHANGED"), err)
	}
	// Only this verified attachment's original binding can own a rejected
	// socket. A rejected consumer never reaches the HTTP parser, but its lost
	// request coverage must be durable before the peer can observe our close.
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, n.rejectHostRouteCapture(owner, in, b, binding, resultErr))
			b.Active.Add(-1)
		}
	}()
	sourceGuards := []store.Doc{}
	if owner.RunID != "" {
		source, sourceRev, e := n.hostRouteAttempt(ctx, s.WorkspaceID, owner.AttemptID)
		if e != nil || source.State != "active" || source.BindingID != b.Info.BindingID || source.AttachmentID != owner.ID || source.LeaseID != owner.LeaseID {
			return devicehostroute.CaptureStream{}, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
		}
		ownerGuards, e := n.hostRouteSourceGuards(ctx, source, true)
		if e != nil {
			return devicehostroute.CaptureStream{}, e
		}
		sourceGuards = append(sourceGuards, ownerGuards...)
		sourceGuards = append(sourceGuards, n.HostRoutes.CaptureLeaseGuards(owner.Selection, owner.LeaseID)...)
		sourceGuards = append(sourceGuards, store.Doc{Kind: "host_route_attempt", ID: source.SourceID, Workspace: s.WorkspaceID, Expected: &sourceRev, ReadOnly: true})
	}
	// Persist the exact binding frozen at acceptance alongside the route/device
	// snapshot. A nearby source or an unrelated App grant cannot satisfy it.
	guards := append(append(n.HostRoutes.CaptureGuards(owner.Selection), sourceGuards...), store.Doc{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sr, ReadOnly: true}, store.Doc{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Expected: &rr, ReadOnly: true}, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: s.WorkspaceID, Expected: &br, ReadOnly: true})
	if err = n.DB.Batch(ctx, guards, "network.host_route_connection_admitted", in.ConnectionID, map[string]any{"routeId": in.Route.RouteID, "attachmentId": owner.ID, "connectionId": in.ConnectionID, "bindingId": binding.BindingID, "sessionId": s.SessionID, "generation": binding.Revision, "sourceStrength": "route-only"}); err != nil {
		return devicehostroute.CaptureStream{}, err
	}
	c := n.newBoundConnLocked(l, in.Conn, b)
	c.sourceHTTP = false
	c.sourceWork.Add(-1)
	c.hostRoute = &contracts.HostRouteFlowSource{RouteID: in.Route.RouteID, AttachmentID: owner.ID, ConnectionID: in.ConnectionID, SourceStrength: "route-only"}
	if err = n.registerSourceLocked(c); err != nil {
		return devicehostroute.CaptureStream{}, err
	}
	c.enterSource()
	b.Active.Add(-1)
	l.conns[c] = true
	done := make(chan struct{})
	return devicehostroute.CaptureStream{Serve: func() error {
		defer close(done)
		defer c.leaveSource()
		n.serveHostRouteHTTP(l, c, owner.Selection.Route)
		c.closeOwnedResource()
		return c.sourceFailure()
	}, Drain: func(ctx context.Context) error { return n.drainHostRouteConnection(ctx, c, done) }}, nil
}

func (n *Netplane) rejectHostRouteCapture(owner hostRouteCapture, in devicehostroute.CaptureConnection, b *runtimeBinding, binding contracts.Binding, cause error) error {
	ctx, cancel := capturePersistence(context.Background())
	defer cancel()
	data := map[string]any{"reason": "host_route_capture_admission_failed", "error": cause.Error(),
		"captureSourceId": in.ConnectionID, "connectionId": in.ConnectionID, "attachmentId": owner.ID,
		"routeId": in.Route.RouteID, "bindingId": binding.BindingID, "sessionId": binding.SessionID,
		"deviceId": binding.DeviceID, "generation": binding.Revision, "sourceStrength": "route-only"}
	guard := preapplicationBindingGuard(owner.WorkspaceID, binding)
	gapErr := n.DB.Batch(ctx, []store.Doc{guard}, "network.capture_gap", binding.BindingID, data)
	if gapErr != nil {
		// Publication loss must interrupt any in-flight recording/query instead
		// of allowing its unchanged event prefix to prove an exact zero count.
		b.recordCleanupFailure(gapErr)
		b.stop()
	}
	closeErr := in.Conn.Close()
	if errors.Is(closeErr, net.ErrClosed) {
		closeErr = nil
	}
	if closeErr != nil {
		b.recordCleanupFailure(closeErr)
		b.stop()
	}
	if err := errors.Join(gapErr, closeErr); err != nil {
		return err
	}
	// This rejected connection has no consumer producer and is actually
	// closed. Its gap affects this window, not a later independent recording.
	data["captureSourceRetired"], data["producersRetired"] = true, true
	err := n.DB.Batch(ctx, []store.Doc{guard}, "network.host_route_connection_retired", binding.BindingID, data)
	if err != nil {
		b.recordCleanupFailure(err)
		b.stop()
	}
	return err
}

func (n *Netplane) serveHostRouteHTTP(l *listener, c *boundConn, route contracts.HostServiceRoute) {
	target, err := netip.ParseAddrPort(route.DeviceAddress)
	if err != nil {
		c.recordSourceFailure(err)
		return
	}
	if n.HostRoutes == nil {
		c.recordSourceFailure(errors.New("DEVICE_ROUTE_MANAGER_UNAVAILABLE"))
		return
	}
	// The route declares only its trust kind; the Vilox CA is resolved by the
	// Engine for this connection. Hostname and chain verification stay on.
	tlsConfig, err := n.HostRoutes.RouteTLSConfig(route)
	if err != nil {
		c.recordSourceFailure(err)
		return
	}
	protocol := "http"
	if tlsConfig != nil {
		protocol = "tls"
	}
	t := newTransparentIngress(n, l, c, protocol, target)
	if err = n.identifySource(c, t.id, ""); err != nil {
		c.recordSourceFailure(err)
		return
	}
	c.registerLiveInputOwner(t)
	t.upstreamAddress = route.HostAddress
	if tlsConfig != nil {
		config := t.transport.TLSClientConfig.Clone()
		config.RootCAs, config.ServerName = tlsConfig.RootCAs, tlsConfig.ServerName
		t.transport.TLSClientConfig = config
	}
	stop := context.AfterFunc(t.ctx, func() { _ = c.Close(); _ = t.close() })
	terminal := "host_route_not_established"
	defer func() { cancelled := t.ctx.Err() != nil; stop(); t.retire(c, terminal, cancelled) }()
	if err = t.event("network.tunnel_opened", "open", ""); err != nil {
		c.recordSourceFailure(err)
		return
	}
	// A raw h2/h1 carrier starts with the client's bytes. It has no CONNECT ack.
	terminal = t.serveHTTP(&transparentSourceConn{Conn: c, owner: t})
}
func (n *Netplane) drainHostRouteConnection(ctx context.Context, c *boundConn, done <-chan struct{}) error {
	drain, cancel := context.WithTimeout(ctx, n.drain)
	defer cancel()
	idle := c.beginDrain(drain)
	protocol := c.goAway()
	if deadline, ok := drain.Deadline(); ok {
		_ = c.SetWriteDeadline(deadline)
	}
	if !c.isIdle() {
		select {
		case <-idle:
		case <-drain.Done():
		}
	}
	if protocol != nil {
		select {
		case <-protocol:
		case <-drain.Done():
		}
	}
	c.closeOwnedResource()
	join, cancelJoin := capturePersistence(ctx)
	defer cancelJoin()
	select {
	case <-done:
		return c.binding.cleanupResult()
	case <-join.Done():
		return errors.Join(errors.New("HOST_ROUTE_CAPTURE_PRODUCERS_UNCONFIRMED"), join.Err())
	}
}

func (n *Netplane) closeHostRouteCapture(ctx context.Context, s Session) error {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	r, revision, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "closed" {
		_, err = n.hostRouteProofLocked(ctx, s)
		return err
	}
	if n.HostRoutes == nil {
		return errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	previous := r.State
	r.State = "closing"
	if err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, Expected: &revision}}, "network.host_route_capture_detach_intent", r.ID, nil); err != nil {
		return err
	}
	if previous != "planned" {
		if err = n.HostRoutes.DetachCapture(ctx, r.Selection, r.ID); err != nil {
			return err
		}
	}
	r.State = "closed"
	r.ProofRef = "host-route-capture-retired:" + r.ID + ":" + r.Selection.OwnerHash
	var latest hostRouteCapture
	revision, err = n.DB.GetInWorkspace(ctx, "host_route_capture", r.ID, s.WorkspaceID, &latest)
	if err != nil {
		return err
	}
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.ID, s.WorkspaceID, &closure)
	if err != nil {
		return err
	}
	want := hostRouteResource(r)
	if latest.State != "closing" || latest.Selection.OwnerHash != r.Selection.OwnerHash || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || closure.Status != "pending" {
		return errors.New("HOST_ROUTE_CAPTURE_CLOSURE_CHANGED")
	}
	closure.Status = "closed"
	closure.ProofRef = r.ProofRef
	rootDocs, e := n.retireCaptureRootDocs(ctx, s.WorkspaceID, r.ID, r.PreparedGeneration)
	if e != nil {
		return e
	}
	docs := append(rootDocs, store.Doc{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, Expected: &revision}, store.Doc{Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Value: closure, Expected: &cr})
	return n.DB.Batch(ctx, docs, "network.host_route_capture_detached", r.ID, map[string]any{"routeId": r.Selection.Route.RouteID, "sourceStrength": "route-only", "producersRetired": true, "wasAttached": previous != "planned"})
}
func (n *Netplane) closeHostRouteSessionCapture(ctx context.Context, workspace, id string, shutdown bool) error {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s); err != nil {
		return err
	}
	if !isHostRouteCapture(s) {
		return nil
	}
	if !shutdown && s.Owner.Kind != "manual" {
		return errors.New("SESSION_BORROWED")
	}
	if shutdown && s.Owner.Kind == "run" {
		if _, err := n.CloseRun(ctx, workspace, id, s.DeviceID, s.Owner.RunID); err != nil {
			return err
		}
	}
	return n.closeHostRouteCapture(ctx, s)
}

// Retain uncertainty after interruption. Startup cannot reconnect an old
// attachment to a newly allocated carrier or silently fall back to a VPN.
func (n *Netplane) interruptHostRouteCapture(ctx context.Context, s Session) error {
	if !isHostRouteCapture(s) {
		return nil
	}
	r, revision, err := n.hostRouteRecord(ctx, s)
	if err != nil {
		return err
	}
	if r.State == "closed" {
		return nil
	}
	r.State = "unresolved"
	var c contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.ID, s.WorkspaceID, &c)
	if err != nil {
		return err
	}
	c.Status = "unresolved"
	c.Reason = "HOST_ROUTE_CAPTURE_HOST_INTERRUPTED"
	return n.DB.Batch(ctx, []store.Doc{{Kind: "host_route_capture", ID: r.ID, Workspace: s.WorkspaceID, Value: r, Expected: &revision}, {Kind: "closure", ID: r.ID, Workspace: s.WorkspaceID, Value: c, Expected: &cr}}, "network.host_route_capture_interrupted", r.ID, nil)
}
