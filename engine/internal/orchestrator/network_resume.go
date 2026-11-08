package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// Cleanup restores the manual generation only after Authority has proved that
// the run's exact device producers have closed.
func (o *Orchestrator) restoreOwnedNetwork(ctx context.Context, workspace string, session contracts.NetworkSession) (contracts.NetworkSession, error) {
	if session.Owner.Kind == "run" {
		clear, err := o.Authority.OwnerDeviceClosed(ctx, workspace, session.Owner.RunID, session.DeviceID)
		if err != nil {
			return session, err
		}
		if !clear {
			return session, errors.New("CRITICAL_RESOURCE_UNRESOLVED")
		}
	}
	return o.Net.Resume(ctx, workspace, session)
}
