package netplane

import (
	"context"
	"errors"
	"net"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A rules revision is not a capture grant. This immutable snapshot owns the
// socket, parser and TLS state even when the Session publishes another rules
// head. Owner/scope/endpoint changes never inherit this source.
type requestSourceGrant struct {
	WorkspaceID, SessionID, DeviceID, RouteID, Address, SourceAddress string
	CaptureScope, NativeCaptureID, HostCaptureID, HostRouteID         string
	ApprovalHash                                                      string
	AttachmentID, GrantedRunID, EndpointID, AttemptID                 string
	Owner                                                             contracts.NetworkSessionOwner
}

func sourceGrant(s Session, b contracts.Binding) requestSourceGrant {
	return requestSourceGrant{WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID,
		RouteID: s.RouteID, Address: s.Address, SourceAddress: s.SourceAddress, CaptureScope: s.Capture.ScopeHash,
		NativeCaptureID: s.Capture.Facts.NativeCaptureID, HostCaptureID: s.Capture.Facts.HostCaptureID,
		HostRouteID: s.Capture.Facts.HostRouteID, AttachmentID: s.Capture.Facts.HostRouteAttachmentID,
		GrantedRunID: s.Capture.GrantedRunID, EndpointID: b.EndpointID, AttemptID: b.AttemptID, Owner: s.Owner, ApprovalHash: captureHash(s.Capture.Grant)}
}

func (n *Netplane) newBoundConnLocked(l *listener, socket net.Conn, b *runtimeBinding) *boundConn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &boundConn{Conn: socket, owner: n, listener: l, binding: b, sourceContext: ctx, cancelSource: cancel,
		sourceGrant: sourceGrant(l.session, b.Info), sourceID: store.ID("ingress")}
	c.sourceWork.done, c.sourceWork.release = make(chan struct{}), func() {}
	c.sourceWork.Add(1) // net/http owns its connection until StateClosed or Hijack.
	c.sourceHTTP = true
	return c
}

func (c *boundConn) enterSource() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sourceClosed {
		return false
	}
	c.sourceWork.Add(1)
	return true
}

func (c *boundConn) leaveSource() {
	c.sourceWork.Add(-1)
	c.finishSource(false)
}

// Physical close and every admitted protocol owner must both retire before
// the source association is released. Owned closure can resume a timed-out
// publication from those same facts without repeating any network operation.
func (c *boundConn) finishSource(reconcile bool) {
	c.owner.mu.Lock()
	defer c.owner.mu.Unlock()
	c.mu.Lock()
	ready := c.sourceClosed && c.sourceCloseConfirmed && !c.sourceRetired && c.sourceWork.Load() == 0
	if c.sourceRetirementErr != nil {
		ready = ready && reconcile && errors.Is(c.sourceRetirementErr, context.DeadlineExceeded)
	} else if reconcile {
		ready = false
	}
	c.mu.Unlock()
	if !ready {
		return
	}
	ctx, cancel := capturePersistence(context.Background())
	defer cancel()
	rows, err := c.owner.DB.NetworkSourceBindings(ctx, c.listener.workspaceID, c.sourceID)
	if err == nil && len(rows) == 0 {
		err = errors.New("NETWORK_SOURCE_ASSOCIATION_MISSING")
	}
	var docs []store.Doc
	for _, row := range rows {
		if row.State != "active" {
			continue
		}
		var old store.NetworkBindingSource
		id := store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID)
		rev, e := c.owner.DB.GetInWorkspace(ctx, "network_binding_source", id, row.WorkspaceID, &old)
		if e != nil || old != row {
			err = errors.Join(err, e, errors.New("NETWORK_SOURCE_ASSOCIATION_CHANGED"))
			break
		}
		row.State, row.RetiredAt = "retired", store.Now()
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: row.WorkspaceID, Value: row, Expected: &rev})
	}
	if err == nil {
		err = c.owner.DB.Batch(ctx, docs, "network.ingress_retired", c.sourceID, nil)
	}
	c.mu.Lock()
	c.sourceRetirementErr = err
	if err != nil {
		c.mu.Unlock()
		return
	}
	c.sourceRetired = true
	c.mu.Unlock()
	c.sourceWork.retire()
	delete(c.listener.conns, c)
}

func (c *boundConn) sourceAssociation(b contracts.Binding) store.NetworkBindingSource {
	generation, captureID := "", ""
	if c.capture != nil {
		generation, captureID = c.capture.Owner.Generation, c.capture.Owner.CaptureID
	}
	if c.hostRoute != nil {
		captureID = c.hostRoute.AttachmentID
	}
	return store.NetworkBindingSource{WorkspaceID: c.listener.workspaceID, BindingID: b.BindingID, SessionID: b.SessionID, DeviceID: b.DeviceID,
		RulesGeneration: b.Revision, OwnerScope: b.OwnerScope, OwnerID: b.OwnerID, AttemptID: b.AttemptID, SourceID: c.sourceID,
		SourceBindingID: c.binding.Info.BindingID, SourceRulesGeneration: c.binding.Info.Revision, SourceGeneration: generation,
		GrantHash: captureHash(c.sourceGrant), SourceKind: store.NetworkSourceIngress, CaptureID: captureID, TunnelID: c.sourceTunnelID, NativeConnectionID: c.sourceNativeID, State: "active"}
}

func (n *Netplane) registerSourceLocked(c *boundConn, guards ...store.Doc) error {
	row := c.sourceAssociation(c.binding.Info)
	ctx, cancel := capturePersistence(context.Background())
	defer cancel()
	docs := append(guards, store.Doc{Kind: "network_binding_source", ID: store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID), Workspace: row.WorkspaceID, Value: row, CreateOnly: true})
	var identity any
	if row.NativeConnectionID != "" {
		identity = map[string]string{"bindingId": row.BindingID, "captureId": row.CaptureID, "nativeConnectionId": row.NativeConnectionID, "tunnelId": row.TunnelID}
	}
	return n.DB.Batch(ctx, docs, "network.ingress_admitted", c.sourceID, identity)
}

func (n *Netplane) sourceHeadDocs(ctx context.Context, l *listener, old, next contracts.Binding) ([]store.Doc, error) {
	rows, err := n.DB.NetworkBindingSources(ctx, l.workspaceID, old.BindingID)
	if err != nil {
		return nil, err
	}
	docs := []store.Doc{}
	expectedRoot := ""
	if id := l.session.Capture.Facts.NativeCaptureID; id != "" {
		switch l.session.Capture.Facts.Platform {
		case "android":
			r, _, e := n.AndroidCapture.record(ctx, l.workspaceID, id)
			if e != nil {
				return nil, e
			}
			expectedRoot = captureRootSourceID(id, r.Plan.Owner.Generation)
		case "harmony":
			r, _, e := n.HarmonyCapture.record(ctx, l.workspaceID, id)
			if e != nil {
				return nil, e
			}
			expectedRoot = captureRootSourceID(id, r.Plan.Owner.Generation)
		case "ios":
			if n.IOSPacketCapture == nil {
				return nil, errors.New("IOS_PACKET_CAPTURE_UNAVAILABLE")
			}
			r, _, e := n.IOSPacketCapture.record(ctx, l.workspaceID, id)
			if e != nil {
				return nil, e
			}
			expectedRoot = captureRootSourceID(id, r.Plan.Owner.Generation)
		default:
			return nil, errors.New("NETWORK_SOURCE_ROOT_PLATFORM_INVALID")
		}
	}
	if id := l.session.Capture.Facts.HostCaptureID; id != "" {
		var r hostCaptureRecord
		if _, e := n.DB.GetInWorkspace(ctx, "host_capture", id, l.workspaceID, &r); e != nil {
			return nil, e
		}
		if r.Pending != "" {
			return nil, errors.New("HOST_CAPTURE_RECONCILIATION_REQUIRED")
		}
		if r.State != "prepared" && r.State != "detached" {
			bridge := n.hostCaptureBridges[id]
			if bridge == nil || bridge.generation == "" {
				return nil, errors.New("HOST_CAPTURE_SOURCE_NOT_ACTIVE")
			}
			source := captureIngressSource{Owner: contracts.NativeNetworkCaptureOwner{NetworkSessionID: l.session.SessionID, DeviceID: l.session.DeviceID, CaptureID: id, Generation: bridge.generation}, PlanHash: id, Manual: true}
			if e := n.hostCaptureRequestAdmissionLocked(l, source); e != nil {
				return nil, e
			}
			expectedRoot = captureRootSourceID(id, bridge.generation)
		}
	}
	if expectedRoot != "" {
		present := false
		for _, row := range rows {
			if row.SourceID == expectedRoot {
				present = true
			}
		}
		if !present {
			return nil, errors.New("NETWORK_CAPTURE_SOURCE_ASSOCIATION_REQUIRED")
		}
	}
	for _, row := range rows {
		if row.State != "active" {
			continue
		}
		if row.SessionID != old.SessionID || row.DeviceID != old.DeviceID || row.RulesGeneration != old.Revision || row.OwnerScope != old.OwnerScope || row.OwnerID != old.OwnerID || row.AttemptID != old.AttemptID {
			return nil, errors.New("NETWORK_SOURCE_ASSOCIATION_OWNER_CHANGED")
		}
		var original store.NetworkBindingSource
		oldID := store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID)
		rev, e := n.DB.GetInWorkspace(ctx, "network_binding_source", oldID, row.WorkspaceID, &original)
		if e != nil || original != row {
			return nil, errors.Join(e, errors.New("NETWORK_SOURCE_ASSOCIATION_CHANGED"))
		}
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: oldID, Workspace: row.WorkspaceID, Expected: &rev, ReadOnly: true})
		row.BindingID, row.RulesGeneration = next.BindingID, next.Revision
		row.OwnerScope, row.OwnerID, row.AttemptID = next.OwnerScope, next.OwnerID, next.AttemptID
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID), Workspace: row.WorkspaceID, Value: row, CreateOnly: true})
	}
	return docs, nil
}

func (c *boundConn) requestSource(b contracts.Binding, flowID string) store.NetworkFlowSource {
	row := c.sourceAssociation(b)
	return store.NetworkFlowSource{FlowID: flowID, WorkspaceID: row.WorkspaceID, BindingID: row.BindingID, SessionID: row.SessionID, DeviceID: row.DeviceID, RulesGeneration: row.RulesGeneration, OwnerScope: row.OwnerScope, OwnerID: row.OwnerID, AttemptID: row.AttemptID, SourceID: row.SourceID, SourceBindingID: row.SourceBindingID, SourceRulesGeneration: row.SourceRulesGeneration, SourceGeneration: row.SourceGeneration, GrantHash: row.GrantHash, SourceKind: row.SourceKind, CaptureID: row.CaptureID, TunnelID: row.TunnelID, NativeConnectionID: row.NativeConnectionID}
}

func (c *boundConn) recordSourceFailure(err error) {
	c.mu.Lock()
	c.sourceErr = errors.Join(c.sourceErr, err)
	c.mu.Unlock()
}

func (c *boundConn) sourceFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return errors.Join(c.sourceErr, c.sourceRetirementErr)
}

// Selection and enter share the publisher's lock. Once admitted, the request
// keeps its exact binding until its body, response and evidence all retire.
func (n *Netplane) acquireRequestBinding(c *boundConn) (*runtimeBinding, func(), error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := c.listener
	if n.shuttingDown || !listenerLive(l) || l.closing || l.retiring || l.captureRestoring || c.sourceContext.Err() != nil {
		return nil, nil, errors.New("NETWORK_CAPTURE_SOURCE_ADMISSION_CLOSED")
	}
	b := l.current
	if c.sourceGrant.EndpointID != "" {
		e := l.endpoints[c.sourceGrant.AttemptID]
		if e == nil || e.closing || e.info.EndpointID != c.sourceGrant.EndpointID {
			return nil, nil, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		b = e.current
	}
	if b == nil || b.Info.OwnerScope == "manual" && l.session.State != "active" || !b.Info.Ready || b.Info.State != "active" || c.sourceGrant != sourceGrant(l.session, b.Info) {
		return nil, nil, errors.New("NETWORK_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	if c.capture != nil && c.capture.Owner.CaptureID == l.session.Capture.Facts.HostCaptureID {
		if err := n.hostCaptureRequestAdmissionLocked(l, *c.capture); err != nil {
			return nil, nil, err
		}
	}
	if err := n.admitIOSPacketRequestLocked(c); err != nil {
		return nil, nil, err
	}
	if !b.enter() {
		return nil, nil, errors.New("NETWORK_BINDING_SEALED")
	}
	return b, func() {
		b.Active.Add(-1)
		n.retireRulesBinding(c.listener, b)
	}, nil
}

// The public material listener is not a packet source. Validate the authenticated
// carrier and consume its persisted revision guards before admitting any dial.
func (n *Netplane) admitIOSPacketRequestLocked(c *boundConn) error {
	if !isIOSPacketCapture(c.listener.session) {
		return nil
	}
	if c.capture == nil {
		return errors.New("IOS_PACKET_CAPTURE_AUTHENTICATED_SOURCE_REQUIRED")
	}
	ctx, cancel := capturePersistence(c.sourceContext)
	defer cancel()
	guards, err := n.iosPacketRequestAdmissionLocked(ctx, c.listener, *c.capture)
	if err != nil {
		return err
	}
	return n.DB.Batch(ctx, guards, "", "", nil)
}

// Called by the final request publisher, never by a detached background job.
// A pending binding remains retained if its closure cannot be committed.
func (n *Netplane) retireRulesBinding(l *listener, b *runtimeBinding) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !b.rulesRetired || b.Active.Load() != 0 || b.Info.State == "sealed" {
		return
	}
	b.stop()
	b.Transport.CloseIdleConnections()
	resource := bindingResource(b.Info)
	if err := b.cleanupResult(); err != nil {
		b.Info.State, resource.Status, resource.Reason = "unresolved", "unresolved", err.Error()
	} else {
		b.Info.State, b.Info.Ready, b.Info.ClosedAt = "sealed", false, store.Now()
		resource.Status, resource.ProofRef = "closed", "sealed-binding:"+b.Info.BindingID
	}
	ctx, cancel := capturePersistence(context.Background())
	defer cancel()
	if err := n.DB.Batch(ctx, []store.Doc{{Kind: "binding", ID: b.Info.BindingID, Workspace: l.workspaceID, Value: b.Info},
		{Kind: "closure", ID: resource.ResourceID, Workspace: l.workspaceID, Value: resource}}, "network.rules_binding_retired", b.Info.BindingID, nil); err != nil {
		b.recordCleanupFailure(err)
		b.Info.State = "unresolved"
	}
}

// Only same-grant manual rules publication enters here. Real owner, endpoint,
// route or capture changes keep activate's explicit source drain/attach path.
func (n *Netplane) publishRulesHeadLocked(ctx context.Context, l *listener, old, next *runtimeBinding, revision int64, guard func(contracts.Binding) ([]store.Doc, error)) (contracts.Binding, error) {
	next.Info.Ready, next.Info.State = true, "active"
	resource := bindingResource(next.Info)
	docs := []store.Doc{{Kind: "binding", ID: next.Info.BindingID, Workspace: l.workspaceID, Value: next.Info, CreateOnly: true},
		{Kind: "closure", ID: resource.ResourceID, Workspace: l.workspaceID, Value: resource, CreateOnly: true}}
	if guard == nil {
		return next.Info, errors.New("NETWORK_RULES_PUBLICATION_OWNER_REQUIRED")
	}
	extra, err := guard(next.Info)
	if err != nil {
		return next.Info, err
	}
	docs = append(docs, extra...)
	sourceDocs, err := n.sourceHeadDocs(ctx, l, old.Info, next.Info)
	if err != nil {
		return next.Info, err
	}
	docs = append(docs, sourceDocs...)
	oldInfo := old.Info
	oldInfo.Ready, oldInfo.State = false, "draining"
	docs = append(docs, store.Doc{Kind: "binding", ID: oldInfo.BindingID, Workspace: l.workspaceID, Value: oldInfo})
	if err = n.DB.Batch(ctx, docs, "network.rules_head_published", next.Info.BindingID,
		map[string]any{"previousBindingId": old.Info.BindingID, "bindingId": next.Info.BindingID, "sourceUnchanged": true}); err != nil {
		return next.Info, err
	}
	old.fenceAdmission()
	old.rulesRetired, old.Info = true, oldInfo
	l.pending = append(l.pending, old)
	l.current = next
	for _, doc := range extra {
		if doc.Kind == "network_session" {
			l.session = doc.Value.(Session)
		}
	}
	close(next.Ready)
	return next.Info, nil
}

// Called before a CONNECT producer publishes admission or reads its original
// payload. Updating this finite identity never moves its birth binding.
func (n *Netplane) identifySource(c *boundConn, tunnel, native string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if c.sourceTunnelID != "" || c.sourceNativeID != "" {
		return errors.New("NETWORK_SOURCE_IDENTITY_ALREADY_SET")
	}
	ctx, cancel := capturePersistence(c.sourceContext)
	defer cancel()
	rows, err := n.DB.NetworkSourceBindings(ctx, c.listener.workspaceID, c.sourceID)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, row := range rows {
		if row.State != "active" || row.TunnelID != "" || row.NativeConnectionID != "" {
			return errors.New("NETWORK_SOURCE_IDENTITY_CHANGED")
		}
		id := store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID)
		var old store.NetworkBindingSource
		rev, e := n.DB.GetInWorkspace(ctx, "network_binding_source", id, row.WorkspaceID, &old)
		if e != nil || old != row {
			return errors.Join(e, errors.New("NETWORK_SOURCE_ASSOCIATION_CHANGED"))
		}
		row.TunnelID, row.NativeConnectionID = tunnel, native
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: row.WorkspaceID, Value: row, Expected: &rev})
	}
	if len(rows) == 0 {
		return errors.New("NETWORK_SOURCE_ASSOCIATION_MISSING")
	}
	if err = n.DB.Batch(ctx, docs, "network.ingress_identified", c.sourceID, nil); err != nil {
		return err
	}
	c.sourceTunnelID, c.sourceNativeID = tunnel, native
	return nil
}

func (c *boundConn) sourceJoined() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.sourceRetired }
