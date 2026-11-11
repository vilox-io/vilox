package providers

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Act has the same durable Engine input identity as other native commands, but
// the device resolves its selector and retains the outcome in its action ledger.
func (r *AgentRegistry) executeAct(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	params := make(map[string]any, len(command.Params)+4)
	for name, value := range command.Params {
		params[name] = value
	}
	params["protocolVersion"], params["actionId"] = command.ProtocolVersion, command.RequestID
	params["sessionId"], params["sequence"] = command.SessionID, command.Sequence
	if command.SessionID != d.SessionID || contracts.Validate("NativeActRequest", params) != nil {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: errors.New("NATIVE_ACT_REQUEST_INVALID")}
	}
	timeout, ok := contracts.JSONInteger(params["timeoutMs"])
	if !ok {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: errors.New("NATIVE_ACT_REQUEST_INVALID")}
	}
	agent, err := r.Get(d)
	if err != nil {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: err}
	}
	if err := ctx.Err(); err != nil {
		return contracts.NativeExecutionReply{}, &TransportError{Cause: err}
	}
	if deadline, bounded := ctx.Deadline(); bounded {
		// The device starts its relative budget on receipt. Admission and lane
		// waiting have already spent the caller's budget; do not grant it again.
		remaining := time.Until(deadline).Milliseconds()
		if remaining < 1 {
			return contracts.NativeExecutionReply{}, &TransportError{Cause: context.DeadlineExceeded}
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	params["timeoutMs"] = timeout
	var result contracts.NativeActResult
	if err := agent.Call(ctx, "act", params, &result); err != nil {
		// The action and its HTTP delivery share the authored deadline. At
		// expiry the peer may still own SDK cleanup before it can commit a
		// terminal ledger entry. Read that exact identity before the owner
		// closes its session; never resend or increase its action timeout.
		var transport *TransportError
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.As(err, &transport) && transport.Written {
			// NativeActQuery permits one long poll of at most 10000 ms. Its
			// native wait and the control response delivery have separate budgets:
			// a response produced at the wait boundary still needs transport time.
			query := contracts.NativeActQuery{ActionID: command.RequestID, SessionID: command.SessionID, WaitMs: 10000}
			confirmation, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(query.WaitMs)*time.Millisecond+nativeControlTimeout)
			defer cancel()
			var retained contracts.NativeActQueryResult
			if queryErr := agent.Call(confirmation, "act/query", query, &retained); queryErr == nil &&
				contracts.Validate("NativeActQueryResult", retained) == nil && retained.ActionID == command.RequestID && retained.Status == "finished" {
				if reply, replyErr := ActExecutionReply(command.RequestID, command.SessionID, retained.Result); replyErr == nil {
					return reply, nil
				}
			}
		}
		return contracts.NativeExecutionReply{}, err
	}
	return ActExecutionReply(command.RequestID, command.SessionID, result)
}

// ActExecutionReply validates and interprets the same native result whether it
// arrives on the original request or is read from the retained action ledger.
func ActExecutionReply(actionID, sessionID string, result contracts.NativeActResult) (contracts.NativeExecutionReply, error) {
	if contracts.Validate("NativeActResult", result) != nil || result.ActionID != actionID || result.SessionID != sessionID {
		return contracts.NativeExecutionReply{}, &ProtocolError{Code: "NATIVE_ACT_REPLY_INVALID"}
	}
	reply := contracts.NativeExecutionReply{RequestID: actionID, SessionID: sessionID, Act: &result, Code: result.Failure}
	switch result.Effect {
	case "unknown":
		reply.Status, reply.Partial = "interrupted", true
	case "applied":
		reply.Status = "completed"
		if result.Failure != "" {
			reply.Status, reply.Partial = "failed", true
		}
	case "not_applied":
		reply.Status = "completed"
		if result.Failure != "" {
			reply.Status = "rejected"
		}
	}
	return reply, nil
}

// QueryAct reconciles one recorded action. A running/unknown result never grants
// permission to resend, and a finished result must match both original IDs.
func (r *AgentRegistry) QueryAct(ctx context.Context, d contracts.Device, query contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	var result contracts.NativeActQueryResult
	if query.SessionID != d.SessionID || contracts.Validate("NativeActQuery", query) != nil {
		return result, errors.New("NATIVE_ACT_QUERY_INVALID")
	}
	agent, err := r.Get(d)
	if err != nil {
		return result, err
	}
	if err := agent.Call(ctx, "act/query", query, &result); err != nil {
		return result, err
	}
	if result.ActionID != query.ActionID {
		return result, &ProtocolError{Code: "NATIVE_ACT_QUERY_IDENTITY_MISMATCH"}
	}
	if result.Status == "finished" {
		if _, err := ActExecutionReply(query.ActionID, query.SessionID, result.Result); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (p *PlatformProvider) QueryAct(ctx context.Context, d contracts.Device, query contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	return p.Registry.QueryAct(ctx, d, query)
}
