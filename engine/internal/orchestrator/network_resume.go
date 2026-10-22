package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// NetworkResume restores a manual session only after its borrower is sealed
// and Authority has proved that borrower's exact device producers are closed.
func (o *Orchestrator) NetworkResume(ctx context.Context, workspace, sessionID, expectedGeneration string) (contracts.NetworkSession, error) {
	var session contracts.NetworkSession
	if _, err := o.Store.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return session, err
	}
	if session.Generation != expectedGeneration {
		return session, store.ErrConflict
	}
	if session.BorrowedBy != "" {
		run, err := o.Status(ctx, workspace, session.BorrowedBy)
		if err != nil {
			return session, err
		}
		if run.SealedAt == "" {
			return session, errors.New("CRITICAL_RESOURCE_UNRESOLVED")
		}
	}
	return o.resumeOwnedNetwork(ctx, workspace, session)
}

// Cleanup enters only after its execution loop has returned; the public entry
// additionally requires a sealed borrower. Both consume the same live closure
// predicate before Netplane can restore the exact manual session generation.
func (o *Orchestrator) resumeOwnedNetwork(ctx context.Context, workspace string, session contracts.NetworkSession) (contracts.NetworkSession, error) {
	if session.BorrowedBy != "" {
		clear, err := o.Authority.OwnerDeviceClosed(ctx, workspace, session.BorrowedBy, session.DeviceID)
		if err != nil {
			return session, err
		}
		if !clear {
			return session, errors.New("CRITICAL_RESOURCE_UNRESOLVED")
		}
	}
	return o.Net.Resume(ctx, workspace, session)
}
