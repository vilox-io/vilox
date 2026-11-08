package orchestrator

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// Extraction is a separate result from the original Goal. Preserve its exact
// failure and source owner instead of erasing successful exploration evidence or
// publishing a draft which omits operations that the source attempt performed.
func (o *Orchestrator) explorationDraftFailure(ctx context.Context, run contracts.Run, attempt contracts.Attempt, cause error) (string, func(), error) {
	diagnostic := map[string]any{
		"runId": run.RunID, "attemptId": attempt.AttemptID, "deviceId": attempt.DeviceID,
		"definitionHash": attempt.DefinitionHash, "code": cause.Error(),
	}
	item, release, err := o.Evidence.PutPinned(ctx, run.WorkspaceID, "exploration_extraction", evidenceJSON(diagnostic))
	if err != nil {
		return "", nil, err
	}
	diagnostic["evidenceId"] = item.EvidenceID
	if err = o.Store.Batch(ctx, nil, "exploration.draft_blocked", attempt.AttemptID, diagnostic); err != nil {
		release()
		return "", nil, err
	}
	return item.EvidenceID, release, nil
}
