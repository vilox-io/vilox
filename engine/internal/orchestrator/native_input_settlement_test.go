package orchestrator

import (
	"context"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

type executeReplyProvider struct {
	providers.Provider
	reply contracts.NativeExecutionReply
	err   error
}

func (p executeReplyProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	return p.reply, p.err
}

func executeCommandOutcome(t *testing.T, reply contracts.NativeExecutionReply) stepOutcome {
	t.Helper()
	run := &cellRun{
		runID:     "run-1",
		attemptID: "attempt-1",
		device:    contracts.Device{DeviceID: "device-1", Epoch: "epoch-1", SessionID: "session-1"},
		provider:  executeReplyProvider{reply: reply},
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "request-1",
		SessionID:       "session-1",
		Sequence:        "1",
		Operation:       "tap",
		Params:          map[string]any{"x": 10, "y": 20},
		TimeoutMs:       1000,
	}
	return run.executeCommand(context.Background(), command, "10,20")
}

func outcomeInput(t *testing.T, outcome stepOutcome) contracts.NativeInput {
	t.Helper()
	input, ok := outcome.Value.(contracts.NativeInput)
	if !ok {
		t.Fatalf("outcome value is %T, expected contracts.NativeInput", outcome.Value)
	}
	if err := contracts.Validate("NativeInput", input); err != nil {
		t.Fatalf("outcome input does not satisfy NativeInput contract: %v", err)
	}
	return input
}

func TestExecuteCommandSettlesCompletedInput(t *testing.T) {
	outcome := executeCommandOutcome(t, contracts.NativeExecutionReply{
		RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "SDK_COMPLETED",
	})
	if outcome.Err != nil {
		t.Fatalf("unexpected error: %v", outcome.Err)
	}
	input := outcomeInput(t, outcome)
	if input.Settlement != "settled_ok" || input.Partial {
		t.Fatalf("unexpected settlement: %q partial=%v", input.Settlement, input.Partial)
	}
	if input.Execution.Status != "completed" || input.FinishedAt == "" || input.CertaintyMode != "native_rpc" {
		t.Fatalf("completed input record is incomplete: %+v", input)
	}
}

func TestExecuteCommandDoesNotSettleCompletedPartialOrUnconfirmed(t *testing.T) {
	cases := []struct {
		name  string
		reply contracts.NativeExecutionReply
	}{
		{
			name:  "partial flag",
			reply: contracts.NativeExecutionReply{RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "SDK_COMPLETED", Partial: true},
		},
		{
			name:  "text mutation unconfirmed",
			reply: contracts.NativeExecutionReply{RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "TEXT_MUTATION_UNCONFIRMED"},
		},
		{
			name:  "unconfirmed suffix",
			reply: contracts.NativeExecutionReply{RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "NATIVE_SDK_COMPLETION_UNCONFIRMED"},
		},
		{
			name:  "completion unavailable",
			reply: contracts.NativeExecutionReply{RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "SDK_COMPLETION_UNAVAILABLE"},
		},
		{
			name:  "timeout code",
			reply: contracts.NativeExecutionReply{RequestID: "request-1", SessionID: "session-1", Status: "completed", Code: "EXECUTION_TIMEOUT"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := executeCommandOutcome(t, tc.reply)
			if outcome.Err == nil {
				t.Fatalf("expected an error for unsettled completion")
			}
			input := outcomeInput(t, outcome)
			if input.Settlement == "settled_ok" || input.Settlement != "interrupted" {
				t.Fatalf("unexpected settlement: %q", input.Settlement)
			}
			if !input.Partial {
				t.Fatalf("unsettled completion must record partial dispatch")
			}
			if input.ErrorCode == "" || input.ErrorCode != outcome.Err.Error() {
				t.Fatalf("unexpected error code: input=%q err=%q", input.ErrorCode, outcome.Err.Error())
			}
			if input.Execution.Status != "completed" || input.FinishedAt == "" || input.CertaintyMode != "native_rpc" {
				t.Fatalf("unsettled input record is incomplete: %+v", input)
			}
		})
	}
}

func TestExecuteCommandFailedPartialRecordsSettledErrorWithDispatchEvidence(t *testing.T) {
	outcome := executeCommandOutcome(t, contracts.NativeExecutionReply{
		RequestID: "request-1", SessionID: "session-1", Status: "failed", Code: "TEXT_MUTATION_UNCONFIRMED", Partial: true,
	})
	if outcome.Err == nil || outcome.Err.Error() != "TEXT_MUTATION_UNCONFIRMED" {
		t.Fatalf("unexpected error: %v", outcome.Err)
	}
	input := outcomeInput(t, outcome)
	if input.Settlement != "settled_error" || !input.Partial || input.ErrorCode != "TEXT_MUTATION_UNCONFIRMED" {
		t.Fatalf("unexpected failed input record: %+v", input)
	}
	if input.Execution.Status != "failed" || input.FinishedAt == "" || input.CertaintyMode != "native_rpc" {
		t.Fatalf("failed input record is incomplete: %+v", input)
	}
}

func TestExecuteCommandRejectedPreflightHasNoPartial(t *testing.T) {
	outcome := executeCommandOutcome(t, contracts.NativeExecutionReply{
		RequestID: "request-1", SessionID: "session-1", Status: "rejected", Code: "EXECUTION_SESSION_BUSY",
	})
	if outcome.Err == nil || outcome.Err.Error() != "EXECUTION_SESSION_BUSY" {
		t.Fatalf("unexpected error: %v", outcome.Err)
	}
	input := outcomeInput(t, outcome)
	if input.Settlement != "rejected_before_effect" || input.Partial || input.ErrorCode != "EXECUTION_SESSION_BUSY" {
		t.Fatalf("unexpected rejected input record: %+v", input)
	}
}

func TestExecuteCommandInterruptedRecordsUnsettledPartial(t *testing.T) {
	outcome := executeCommandOutcome(t, contracts.NativeExecutionReply{
		RequestID: "request-1", SessionID: "session-1", Status: "interrupted", Code: "NATIVE_SESSION_STOPPING", Partial: true,
	})
	if outcome.Err == nil || outcome.Err.Error() != "NATIVE_SESSION_STOPPING" {
		t.Fatalf("unexpected error: %v", outcome.Err)
	}
	input := outcomeInput(t, outcome)
	if input.Settlement != "interrupted" || !input.Partial || input.ErrorCode != "NATIVE_SESSION_STOPPING" {
		t.Fatalf("unexpected interrupted input record: %+v", input)
	}
}
