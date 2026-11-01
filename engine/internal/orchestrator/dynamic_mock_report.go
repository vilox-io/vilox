package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) reportRuleSnapshots(ctx context.Context, run contracts.Run, attempts []contracts.Attempt) ([]contracts.NetworkRuleSnapshot, error) {
	bindings := []string{}
	owners := map[string]string{}
	for _, attempt := range attempts {
		if attempt.BindingID != "" {
			bindings = append(bindings, attempt.BindingID)
			owners[attempt.BindingID] = attempt.AttemptID
		}
	}
	if len(bindings) == 0 {
		return []contracts.NetworkRuleSnapshot{}, nil
	}
	if o.Net == nil {
		return nil, errors.New("REPORT_NETWORK_SOURCE_UNAVAILABLE")
	}
	snapshots, err := o.Net.FreezeAttemptRuleSnapshots(ctx, run.WorkspaceID, bindings)
	if err != nil {
		return nil, err
	}
	for _, snapshot := range snapshots {
		var binding contracts.Binding
		if _, err := o.Store.GetInWorkspace(ctx, "binding", snapshot.BindingID, run.WorkspaceID, &binding); err != nil {
			return nil, err
		}
		if owners[snapshot.BindingID] != snapshot.AttemptID || binding.OwnerID != run.RunID {
			return nil, errors.New("REPORT_NETWORK_SNAPSHOT_OWNER_MISMATCH")
		}
	}
	return snapshots, nil
}
