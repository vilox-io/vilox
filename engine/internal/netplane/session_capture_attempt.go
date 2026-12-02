package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (n *Netplane) settleManualCapture(ctx context.Context, p contracts.NetworkSessionOwner, s Session) (Session, error) {
	if isExplicitProxyCapture(s) {
		return s, nil
	}
	if s.Handover.ManualCapture.Scope.Requested.Kind == "host-route" {
		return s, errors.New("HOST_ROUTE_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	return s, nil
}

func (n *Netplane) suspendSessionCapture(ctx context.Context, s Session) error {
	if isExplicitProxyCapture(s) {
		return nil
	} // Borrow/close fence the actual bindings and sockets.
	if isHostRouteCapture(s) {
		return n.closeHostRouteCapture(ctx, s)
	}
	return nil
}

func captureCurrentSession(ctx context.Context, n *Netplane, workspace, id string) (Session, error) {
	var s Session
	_, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s)
	if errors.Is(err, store.ErrNotFound) {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return s, err
}
