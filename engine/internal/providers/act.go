package providers

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Act has the same durable Engine input identity as other native commands, but
// the device resolves its selector.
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
	if _, err := r.Get(d); err != nil {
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
	call := func(device contracts.Device) (contracts.NativeActResult, error) {
		callAgent, err := r.Get(device)
		if err != nil {
			return contracts.NativeActResult{}, err
		}
		wire := make(map[string]any, len(params))
		for name, value := range params {
			wire[name] = value
		}
		wire["sessionId"] = device.SessionID
		var result contracts.NativeActResult
		if err := callAgent.Call(ctx, "act", wire, &result); err != nil {
			return contracts.NativeActResult{}, err
		}
		return result, nil
	}
	result, err := call(d)
	if err == nil {
		return ActExecutionReply(command.RequestID, command.SessionID, result)
	}
	// The written-bytes boundary is the only honest retry rule for input: an
	// act whose bytes never left this process provably never reached the
	// runner's dedup journal, so replaying it against the rebuilt session
	// cannot double-apply. Anything written is the caller's failure to keep.
	retryResult := result
	finalErr := r.recoverAct(ctx, d, err, func(device contracts.Device) error {
		var retryErr error
		retryResult, retryErr = call(device)
		return retryErr
	})
	if finalErr == nil {
		return ActExecutionReply(command.RequestID, retryResult.SessionID, retryResult)
	}
	return contracts.NativeExecutionReply{}, finalErr
}

// ActExecutionReply validates and interprets the native result.
func ActExecutionReply(actionID, sessionID string, result contracts.NativeActResult) (contracts.NativeExecutionReply, error) {
	if contracts.Validate("NativeActResult", result) != nil || result.ActionID != actionID || result.SessionID != sessionID {
		return contracts.NativeExecutionReply{}, &ProtocolError{Code: "NATIVE_ACT_REPLY_INVALID"}
	}
	reply := contracts.NativeExecutionReply{RequestID: actionID, SessionID: sessionID, Act: &result, Code: result.Failure}
	switch result.Effect {
	case "unknown":
		if result.Failure == "" && result.Diagnostics.LastInput.Code == "TEXT_MUTATION_UNCONFIRMED" {
			reply.Status, reply.Partial = "completed", true
			reply.Code = result.Diagnostics.LastInput.Code
		} else {
			reply.Status, reply.Partial = "interrupted", true
		}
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
