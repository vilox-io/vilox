package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// The source owner closes the previous App generation before a new client can
// join the same route. A non-ok operation is failed with its platform code.
func (o *Orchestrator) prepareAttemptSourceClient(ctx context.Context, run contracts.Run, definition workersup.Definition, attempt contracts.Attempt, hold contracts.Hold, session string, client contracts.NetworkEndpointClient) error {
	budget, err := frozenAttemptNetworkLifecycleBudget(definition)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	source, required, err := o.Net.PrepareAttemptSource(ctx, run.WorkspaceID, session, attempt.DeviceID, run.RunID, attempt.AttemptID, client)
	if err != nil {
		return err
	}
	if !required {
		return nil
	}
	if source.SourceID == "" || source.WorkspaceID != run.WorkspaceID || source.RunID != run.RunID || source.AttemptID != attempt.AttemptID || source.DeviceID != attempt.DeviceID || source.SessionID != session || source.ClientGeneration != hold.HoldID || source.DefinitionHash != client.DefinitionHash || source.AppID != client.AppID {
		return errors.New("SOURCE_CLIENT_OWNER_UNCONFIRMED")
	}
	input, err := o.Authority.Input(ctx, run.WorkspaceID, hold.HoldID, attempt.AttemptID, store.ID("app_source_terminate"), "terminate", map[string]any{"app": client.AppID}, "")
	if err != nil {
		return err
	}
	if input.Settlement != "settled_ok" {
		return fmt.Errorf("SOURCE_CLIENT_TERMINATION_FAILED: %s", input.ErrorCode)
	}
	return o.Net.ConfirmAttemptSourceClient(ctx, run.WorkspaceID, source.SourceID, input.InputID)
}

func frozenAttemptNetworkLifecycleBudget(def workersup.Definition) (time.Duration, error) {
	run, _ := def.Config["run"].(map[string]any)
	timeouts, _ := run["timeouts"].(map[string]any)
	declared, _ := timeouts["lifecycleSettle"].(string)
	budget, err := time.ParseDuration(declared)
	if err != nil || budget <= 0 {
		return 0, errors.New("INVALID_LIFECYCLE_SETTLEMENT_BUDGET")
	}
	return budget, nil
}

// Only the formal Android network setup uses this frozen lifecycle budget.
// The author receives a separate execution context after setup completes.
func attemptNetworkSetupContext(ctx context.Context, def workersup.Definition, device contracts.Device) (context.Context, context.CancelFunc, error) {
	if device.Platform != "android" {
		return ctx, func() {}, nil
	}
	budget, err := frozenAttemptNetworkLifecycleBudget(def)
	if err != nil {
		return nil, nil, err
	}
	setup, cancel := context.WithTimeout(ctx, budget)
	return setup, cancel, nil
}

// Finish has no live author context. Classify the exact durable binding before
// allocating a fresh cleanup deadline. Netplane owns the original Stop intent:
// a later invocation cannot replace its recorded timeout or dispatch it again.
func (o *Orchestrator) closeAttemptNetwork(r contracts.Run, def workersup.Definition, attempt contracts.Attempt) (resultErr error) {
	defer func() {
		if attempt.BindingID == "" {
			return
		}
		// CloseAttempt drains real host producers before the normal handoff.
		// If it fails, preserve the checked committed prefix without claiming
		// the source or missing future bytes are complete.
		refs, err := o.Net.TransportEvidenceRefs(context.Background(), r.WorkspaceID, attempt.BindingID,
			r.NetworkSessions[attempt.DeviceID], attempt.DeviceID, r.RunID, attempt.AttemptID)
		var handoffErr error
		if len(refs) > 0 {
			handoffErr = o.addAttemptEvidence(context.Background(), r.WorkspaceID, attempt.AttemptID, refs)
		}
		resultErr = errors.Join(resultErr, err, handoffErr)
	}()
	ctx := context.Background()
	if attempt.BindingID != "" {
		required, err := o.Net.AttemptCaptureRequired(ctx, r.WorkspaceID, attempt.BindingID)
		if err != nil {
			return err
		}
		if required {
			budget, err := frozenAttemptNetworkLifecycleBudget(def)
			if err != nil {
				return err
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, budget)
			defer cancel()
		}
	}
	return o.Net.CloseAttempt(ctx, r.WorkspaceID, r.NetworkSessions[attempt.DeviceID], attempt.DeviceID, r.RunID, attempt.AttemptID)
}
