package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) reportMockStates(ctx context.Context, run contracts.Run, attempts []contracts.Attempt) ([]string, []contracts.NetworkMockSnapshot, error) {
	bindings := []string{}
	for _, attempt := range attempts {
		if attempt.BindingID != "" {
			bindings = append(bindings, attempt.BindingID)
		}
	}
	if len(bindings) == 0 {
		return []string{}, []contracts.NetworkMockSnapshot{}, nil
	}
	if o.Net == nil {
		return nil, nil, errors.New("REPORT_NETWORK_SOURCE_UNAVAILABLE")
	}
	return o.Net.FreezeMockSnapshots(ctx, run.WorkspaceID, bindings)
}
