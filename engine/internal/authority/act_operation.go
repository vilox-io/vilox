package authority

import (
	"context"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func (n *nativeOperation) act(ctx context.Context, params map[string]any) (contracts.NativeInput, error) {
	if err := ctx.Err(); err != nil {
		return contracts.NativeInput{}, err
	}
	ordinal := len(n.journal.Outcome.InputRefs)
	childID := "native_child_" + digest.Hash([]byte(n.journal.OperationID+":"+strconv.Itoa(ordinal)))
	authored := map[string]any{"nativeOperationId": n.journal.OperationID, "requestHash": n.journal.RequestHash, "child": ordinal, "operation": "act"}
	hash, err := n.scope.authority.InputRequestHash(n.scope.workspace, authored)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	n.journal.Outcome.InputRefs = append(n.journal.Outcome.InputRefs, childID)
	if err := n.save(ctx); err != nil {
		return contracts.NativeInput{}, err
	}
	input, inputErr := n.scope.authority.input(ctx, n.scope.workspace, n.scope.hold.HoldID, n.scope.attempt, childID, "act", params, "", hash, nil, false)
	if input.InputID == "" {
		n.journal.Outcome.InputRefs = n.journal.Outcome.InputRefs[:ordinal]
	}
	n.journal.Outcome.Act = input.Execution.Act
	n.effected = n.effected || input.Execution.Act != nil && input.Execution.Act.Effect == "applied"
	refs, evidenceErr := n.scope.authority.actEvidenceRefs(context.WithoutCancel(ctx), n.scope.workspace, childID)
	n.journal.Outcome.EvidenceRefs = addRefs(n.journal.Outcome.EvidenceRefs, refs...)
	if inputErr != nil {
		return input, inputErr
	}
	if evidenceErr != nil {
		return input, evidenceErr
	}
	if input.Execution.Act == nil {
		return input, errors.New("NATIVE_ACT_RESULT_REQUIRED")
	}
	if input.Execution.Act.Failure != "" {
		return input, errors.New(input.Execution.Act.Failure)
	}
	if input.Execution.Act.Effect == "unknown" {
		return input, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: input.InputID, Settlement: input.Settlement}
	}
	for _, ref := range refs {
		var item contracts.EvidenceItem
		if _, err := n.scope.authority.Store.GetInWorkspace(context.WithoutCancel(ctx), "evidence", ref, n.scope.workspace, &item); err != nil {
			return input, err
		}
		if item.Truncated {
			return input, errors.New("ACT_CAPTURE_TRUNCATED")
		}
	}
	state, err := n.scope.authority.Store.InputState(context.WithoutCancel(ctx), n.scope.hold.OwnerID, n.scope.device.DeviceID)
	if err != nil {
		return input, err
	}
	if state.Pending || state.AfterInput != input.InputID {
		return input, errors.New("ACTIONABILITY_INPUT_CHANGED")
	}
	n.scope.inputs = state
	return input, nil
}

func (n *nativeOperation) finishAct(ctx context.Context, params map[string]any) (contracts.NativeOperationOutcome, error) {
	input, err := n.act(ctx, params)
	if err != nil {
		return n.finish(ctx, "failed", err)
	}
	if input.Execution.Act.Effect == "not_applied" {
		return n.finish(ctx, "noop", nil)
	}
	return n.finish(ctx, "succeeded", nil)
}
