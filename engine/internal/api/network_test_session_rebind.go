package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/netplane"
)

type networkTestSessionRebindParams struct {
	SessionRef       string `json:"sessionRef"`
	ExpectedRevision string `json:"expectedRevision"`
}

// RebindRunSession handles the same carrier change at the next untouched
// cell, after the previous attempt has released its endpoint.
func (s *Server) RebindRunSession(ctx context.Context, run contracts.Run, device string) error {
	id := run.NetworkSessions[device]
	var session netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", id, run.WorkspaceID, &session); err != nil {
		return err
	}
	if session.DeviceID != device || session.Owner.RunID != run.RunID ||
		session.Owner.DefinitionHash != run.DefinitionHash || !netplane.RunRebindOwner(session) {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	lifecycle, _, _, err := s.Net.NetworkTestLifecycle(ctx, session)
	if err != nil || lifecycle.Admits() {
		return err
	}
	if lifecycle.State != "rebinding" {
		return lifecycle.AdmissionError()
	}
	principal, err := s.autoRebindPrincipal(ctx, run.WorkspaceID, sessionPrincipalID(session))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, autoRebindTimeout)
	defer cancel()
	_, err = s.rebindNetworkTestSession(ctx, principal, run.WorkspaceID, networkTestSessionRebindParams{SessionRef: id, ExpectedRevision: session.Generation})
	if errs.HasCode(err, codeNetworkTestSessionRebindInProgress) {
		// The caller revalidates this exact Session after its owner returns.
		return s.rebinds.wait(ctx, id)
	}
	if errs.HasCode(err, "NETWORK_TEST_SESSION_NOT_REBINDING") {
		// A notification may have completed the rebind before we entered.
		return s.Net.ValidateSessionSelection(ctx, run.WorkspaceID, id, device)
	}
	return err
}

// rebindNetworkTestSession is the only rebinding entry, shared by the manual
// API and automatic recovery. One executor runs per Session in this Engine; a
// second caller is refused instead of racing the same carrier, and a device
// change observed meanwhile re-drives the automatic path once it returns.
func (s *Server) rebindNetworkTestSession(ctx context.Context, p authz.Principal, workspace string, params networkTestSessionRebindParams) (networkTestSession, error) {
	if !s.rebinds.enter(params.SessionRef) {
		return networkTestSession{}, errors.New(codeNetworkTestSessionRebindInProgress)
	}
	defer func() {
		if s.rebinds.leave(params.SessionRef) {
			go s.redriveAutoRebind(workspace, params.SessionRef)
		}
	}()
	result, err := s.runNetworkTestSessionRebind(ctx, p, workspace, params)
	if err != nil {
		// The exact code stays on the verifying Session; verifying is never
		// cleared here, so no input is admitted and nothing is replayed.
		err = errors.Join(err, s.Net.RecordNetworkTestRebindFailure(context.WithoutCancel(ctx), workspace, params.SessionRef, p.ID, err))
	}
	return result, err
}

// runNetworkTestSessionRebind is the rebinding executor. It keeps the same
// Session, owner, scope hash and grant; the platform route resolver decides
// what moves to the current carrier: the device route always, and for an
// address-pair route also the listener address pair and the packet carrier.
// Every failure leaves the Session in rebinding with the exact code; no input
// is admitted or replayed.
func (s *Server) runNetworkTestSessionRebind(ctx context.Context, p authz.Principal, workspace string, params networkTestSessionRebindParams) (networkTestSession, error) {
	var result networkTestSession
	if s.Net.Routes == nil {
		return result, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	var current netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", params.SessionRef, workspace, &current); err != nil {
		return result, err
	}
	if sessionPrincipalID(current) != p.ID {
		return result, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	session, device, err := s.Net.BeginNetworkTestRebind(ctx, workspace, params.SessionRef, params.ExpectedRevision)
	if err != nil {
		return result, err
	}
	route, err := resolveNetworkTestRoute(device)
	if err != nil {
		return result, err
	}
	requireActive := false
	if route.AddressPair {
		// The PacketTunnel source stays bound to the same Agent control and
		// persistent VPN configuration; only the listener address pair, the
		// direct route and the packet carrier move to the current network.
		var facts []contracts.NativeNetworkInterface
		device, facts, err = s.Authority.RebindNetworkInterfaces(ctx, device, workspace, session.SessionID, p.ID, "rebind:"+session.SessionID+":"+device.ConnectionGeneration)
		if err != nil {
			return result, err
		}
		listen, source, pairErr := route.listenPair(ctx, facts)
		if pairErr != nil {
			return result, pairErr
		}
		requireActive = session.Capture.State == "active"
		if err = s.Net.RetireRebindIOSPacketCapture(ctx, workspace, session.SessionID); err != nil {
			return result, err
		}
		if session.RouteID != "" {
			if _, err = s.Net.Routes.Close(ctx, workspace, session.RouteID); err != nil {
				return result, err
			}
			session.RouteID = ""
		}
		if session, err = s.Net.ReplaceRebindListener(ctx, workspace, session.SessionID, listen, source); err != nil {
			return result, err
		}
	}
	request, err := route.request(session.Address)
	if err != nil {
		return result, err
	}
	if session.RouteID != "" {
		// The lost carrier's route is formally closed (or proven absent)
		// before the same port is claimed on the current carrier.
		if _, err = s.Net.Routes.Close(ctx, workspace, session.RouteID); err != nil {
			return result, err
		}
	}
	if _, err = s.Net.PrepareProxyRoute(ctx, workspace, session.SessionID, device, request); err != nil {
		return result, err
	}
	if err = s.verifyNetworkTestRoute(ctx, p, workspace, session, route, requireActive); err != nil {
		return result, err
	}
	if err = s.Net.PrepareHostRouteRunRebind(ctx, workspace, session.SessionID, device); err != nil {
		return result, err
	}
	if session, err = s.Net.FinishNetworkTestRebind(ctx, workspace, session.SessionID, device); err != nil {
		return result, err
	}
	return s.projectNetworkTestSession(ctx, workspace, session, "", "")
}

func sessionPrincipalID(s netplane.Session) string {
	if s.Owner.Kind == "manual" {
		return s.Owner.PrincipalID
	}
	return s.Handover.ManualOwner.PrincipalID
}
