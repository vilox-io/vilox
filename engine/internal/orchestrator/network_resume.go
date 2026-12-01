package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

// Close this exact run's bindings and routes, then restore the selected manual
// session. The close is the liveness boundary; no separate receipt is needed.
func (o *Orchestrator) restoreOwnedNetwork(ctx context.Context, workspace string, session contracts.NetworkSession) (contracts.NetworkSession, error) {
	if session.Owner.Kind == "run" {
		if _, err := o.Net.CloseRun(ctx, workspace, session.SessionID, session.DeviceID, session.Owner.RunID); err != nil {
			return session, err
		}
	}
	return o.Net.Resume(ctx, workspace, session)
}
