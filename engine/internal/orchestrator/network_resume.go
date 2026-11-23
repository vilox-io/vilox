package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// Cleanup first retires bindings and routes owned by this exact run. Authority
// can then prove that the device producers are closed before the manual
// generation is restored. Checking Authority first is circular because its
// release predicate includes the run-owned route closures that CloseRun
// retires here.
func (o *Orchestrator) restoreOwnedNetwork(ctx context.Context, workspace string, session contracts.NetworkSession) (contracts.NetworkSession, error) {
	if session.Owner.Kind == "run" {
		if _, err := o.Net.CloseRun(ctx, workspace, session.SessionID, session.DeviceID, session.Owner.RunID); err != nil {
			return session, err
		}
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
