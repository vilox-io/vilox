package netplane

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	"dev.vilox/engine/internal/store"
)

// Caller holds n.mu, so a close/borrow cannot slip between the actual listener
// ownership check and the SQLite CAS claim. Rule generation is pinned at claim;
// listenerID identifies the listener lifetime rather than a process PID/port.
func (s *IOSPreparationService) liveBindingLocked(ctx context.Context, workspace, sessionID, app string, expected *iospreparation.Binding) (iospreparation.Binding, []byte, []store.Doc, error) {
	var empty iospreparation.Binding
	var session Session
	sr, e := s.n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if e != nil {
		return empty, nil, nil, e
	}
	l := s.n.listeners[sessionID]
	if s.n.shuttingDown || session.SessionID != sessionID || session.WorkspaceID != workspace || session.DeviceID == "" || session.State != "active" || session.BorrowedBy != "" || !listenerLive(l) || l.captureRestoring || !sameSession(l.session, session) || l.current == nil || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != sessionID || l.current.Info.BindingID != session.BindingID {
		return empty, nil, nil, errors.New("IOS_PREPARATION_ACTIVE_MANUAL_SESSION_REQUIRED")
	}
	var ws contracts.Workspace
	wr, e := s.n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &ws)
	if e != nil {
		return empty, nil, nil, e
	}
	if app == "" || ws.Apps["ios"] != app && !slices.Contains(ws.AllowedApps["ios"], app) {
		return empty, nil, nil, errors.New("IOS_PREPARATION_APP_SCOPE_REQUIRED")
	}
	var device contracts.Device
	dr, e := s.n.DB.Get(ctx, "device", session.DeviceID, &device)
	if e != nil {
		return empty, nil, nil, e
	}
	if device.DeviceID != session.DeviceID || device.Platform != "ios" || device.Presence.Status != "present" || device.PlatformIdentityRef == "" || device.DebugTarget == "" || device.BootIdentity == "" || device.ConnectionGeneration == "" {
		return empty, nil, nil, errors.New("IOS_PREPARATION_DEVICE_IDENTITY_REQUIRED")
	}
	var route contracts.ProxyRoute
	rr, e := s.n.DB.GetInWorkspace(ctx, "proxy_route", session.RouteID, workspace, &route)
	if e != nil {
		return empty, nil, nil, e
	}
	if route.RouteID != session.RouteID || route.WorkspaceID != workspace || route.SessionID != sessionID || route.DeviceID != device.DeviceID || route.StudioInstance != s.config.EngineInstance || route.EndpointID != "" || route.Kind != "direct" || route.Platform != "ios" || route.RuntimeKind != device.Kind || route.State != "ready" || route.ProofRef == "" || route.HostAddress != session.Address || route.PlatformIdentityRef != device.PlatformIdentityRef || route.DebugTarget != device.DebugTarget || route.BootIdentity != device.BootIdentity || route.ConnectionGeneration != device.ConnectionGeneration {
		return empty, nil, nil, errors.New("IOS_PREPARATION_EXACT_MANUAL_ROUTE_REQUIRED")
	}
	var routeClosure contracts.ResourceClosure
	rcr, e := s.n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, workspace, &routeClosure)
	if e != nil {
		return empty, nil, nil, e
	}
	if routeClosure.Kind != "proxy_route" || routeClosure.OwnerScope != "manual" || routeClosure.OwnerID != sessionID || routeClosure.DeviceID != device.DeviceID || routeClosure.Status != "pending" || routeClosure.ProofRef != route.ProofRef {
		return empty, nil, nil, errors.New("IOS_PREPARATION_ROUTE_CLOSURE_CHANGED")
	}
	var binding contracts.Binding
	br, e := s.n.DB.GetInWorkspace(ctx, "binding", session.BindingID, workspace, &binding)
	if e != nil {
		return empty, nil, nil, e
	}
	if binding.BindingID != session.BindingID || binding.SessionID != sessionID || binding.DeviceID != device.DeviceID || binding.OwnerScope != "manual" || binding.OwnerID != sessionID || binding.State != "active" || !binding.Ready {
		return empty, nil, nil, errors.New("IOS_PREPARATION_BINDING_CHANGED")
	}
	var savedCA struct {
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"privateKey"`
	}
	cr, e := s.n.DB.GetInWorkspace(ctx, "network_ca", "ca/"+workspace, workspace, &savedCA)
	if e != nil {
		return empty, nil, nil, e
	}
	block, rest := pem.Decode([]byte(savedCA.Certificate))
	if block == nil || len(bytes.TrimSpace(rest)) != 0 || block.Type != "CERTIFICATE" {
		return empty, nil, nil, errors.New("IOS_PREPARATION_CA_INVALID")
	}
	cert, e := x509.ParseCertificate(block.Bytes)
	if e != nil || l.CA == nil || l.CA.Cert == nil || !bytes.Equal(cert.Raw, l.CA.Cert.Raw) {
		return empty, nil, nil, errors.New("IOS_PREPARATION_LISTENER_CA_CHANGED")
	}
	if l.iosLifetimeID == "" {
		l.iosLifetimeID = store.ID("ios_listener")
	}
	b := iospreparation.Binding{EngineInstance: s.config.EngineInstance, WorkspaceID: workspace, SessionID: sessionID, ListenerID: l.iosLifetimeID, HostAddress: session.Address, SessionGeneration: session.Generation, NetworkBindingID: session.BindingID, RouteID: route.RouteID, DeviceID: device.DeviceID, PlatformIdentity: device.PlatformIdentityRef, DebugTarget: device.DebugTarget, BootIdentity: device.BootIdentity, ConnectionGeneration: device.ConnectionGeneration, AppID: app, RuntimeKind: device.Kind, ProxyAddress: route.ProxyAddress, CASHA256: digest.Hash(cert.Raw)}
	if expected != nil && b != *expected {
		return empty, nil, nil, errors.New("IOS_PREPARATION_OWNER_CHANGED")
	}
	docs := []store.Doc{
		{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wr, ReadOnly: true},
		{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sr, ReadOnly: true},
		{Kind: "device", ID: device.DeviceID, Expected: &dr, ReadOnly: true},
		{Kind: "proxy_route", ID: route.RouteID, Workspace: workspace, Expected: &rr, ReadOnly: true},
		{Kind: "closure", ID: route.ResourceID, Workspace: workspace, Expected: &rcr, ReadOnly: true},
		{Kind: "binding", ID: binding.BindingID, Workspace: workspace, Expected: &br, ReadOnly: true},
		{Kind: "network_ca", ID: "ca/" + workspace, Workspace: workspace, Expected: &cr, ReadOnly: true},
	}
	return b, append([]byte(nil), cert.Raw...), docs, nil
}

func (s *IOSPreparationService) validateLive(ctx context.Context, b iospreparation.Binding) error {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	_, _, _, e := s.liveBindingLocked(ctx, b.WorkspaceID, b.SessionID, b.AppID, &b)
	return e
}

func preparationCreateDocument(r iospreparation.Record) store.Doc {
	return store.Doc{Kind: "ios_capture_preparation", ID: r.Plan.ID, Workspace: r.Plan.Binding.WorkspaceID, Value: iosPreparationDocument{Record: r}, CreateOnly: true}
}
func (s *IOSPreparationService) document(ctx context.Context, workspace, id string) (d iosPreparationDocument, revision int64, e error) {
	revision, e = s.n.DB.GetInWorkspace(ctx, "ios_capture_preparation", id, workspace, &d)
	if e == nil && (d.Record.Plan.ID != id || d.Record.Plan.Binding.WorkspaceID != workspace || d.Record.Plan.Hash != iospreparation.PlanHash(d.Record.Plan) || d.Record.Plan.BindingHash != iospreparation.BindingHash(d.Record.Plan.Binding)) {
		e = errors.New("IOS_PREPARATION_RECORD_OWNER_CHANGED")
	}
	return
}
