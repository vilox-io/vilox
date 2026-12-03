package authority

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type actQuerier interface {
	QueryAct(context.Context, contracts.Device, contracts.NativeActQuery) (contracts.NativeActQueryResult, error)
}

// A broken carrier does not finish the action on the phone. Keep the original
// dispatch alive within its existing deadline and read only that action's
// retained result. No path here calls Execute a second time or opens a session.
func (n *inputDispatch) recoverActDelivery(ctx context.Context, original error) (contracts.NativeExecutionReply, error) {
	var empty contracts.NativeExecutionReply
	var transport *providers.TransportError
	querier, supported := n.admission.provider.(actQuerier)
	if !supported || !errors.As(original, &transport) || !transport.Written || ctx.Err() != nil {
		return empty, original
	}
	a, expected := n.admission.authority, n.device
	for {
		attached, err := a.Reattach(ctx, n.admission.workspace, expected)
		if err != nil {
			return empty, errors.Join(original, err)
		}
		expected = attached
		for {
			if err := ctx.Err(); err != nil {
				return empty, errors.Join(original, err)
			}
			waitMs := int64(10000)
			if deadline, bounded := ctx.Deadline(); bounded {
				remaining := time.Until(deadline).Milliseconds()
				if remaining < 1 {
					return empty, errors.Join(original, context.DeadlineExceeded)
				}
				if remaining < waitMs {
					waitMs = remaining
				}
			}
			query := contracts.NativeActQuery{ActionID: n.input.InputID, SessionID: n.input.SessionID, WaitMs: waitMs}
			retained, err := querier.QueryAct(ctx, attached, query)
			if err != nil {
				var disconnected *providers.TransportError
				if errors.As(err, &disconnected) && ctx.Err() == nil {
					break
				}
				return empty, errors.Join(original, err)
			}
			switch retained.Status {
			case "finished":
				return providers.ActExecutionReply(n.input.InputID, n.input.SessionID, retained.Result)
			case "running":
				// NativeActQuery long-polls the original action, sharing its deadline.
				continue
			default:
				// Missing history is not proof that the original input had no effect.
				return empty, original
			}
		}
	}
}
