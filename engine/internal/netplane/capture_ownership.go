package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/store"
)

func (n *Netplane) captureAdmissionLocked(ctx context.Context, session Session) ([]store.Doc, error) {
	if isExplicitProxyCapture(session) {
		return n.explicitProxyGuardsLocked(ctx, session)
	}
	if isHostRouteCapture(session) {
		return n.hostRouteProofLocked(ctx, session)
	}
	return nil, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
}

func (n *Netplane) captureProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	if isExplicitProxyCapture(s) {
		return nil, nil
	} // Ordinary route/endpoint closure owns these sockets.
	if isHostRouteCapture(s) {
		return n.hostRouteProofLocked(ctx, s)
	}
	return nil, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
}
