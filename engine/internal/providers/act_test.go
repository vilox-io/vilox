package providers

import (
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func nativeActReplyResult(effect, failure, lastStatus, lastCode string) contracts.NativeActResult {
	result := contracts.NativeActResult{
		ActionID:  "action-1",
		SessionID: "session-1",
		Effect:    effect,
		Failure:   failure,
		Timing:    contracts.NativeActTiming{},
	}
	if lastCode != "" {
		result.Diagnostics = contracts.NativeActDiagnostics{
			Phase: "act",
			LastInput: contracts.NativeActInputDiagnostics{
				Status: lastStatus,
				Code:   lastCode,
				Effect: effect,
			},
		}
	}
	return result
}

func TestActExecutionReplyUnknownEffectWithFailureIsInterruptedPartial(t *testing.T) {
	reply, err := ActExecutionReply("action-1", "session-1", nativeActReplyResult(
		"unknown", "INJECTION_UNCONFIRMED", "interrupted", "SDK_COMPLETION_UNAVAILABLE"))
	if err != nil {
		t.Fatalf("ActExecutionReply returned error: %v", err)
	}
	if reply.Status != "interrupted" || !reply.Partial || reply.Code != "INJECTION_UNCONFIRMED" {
		t.Fatalf("unexpected reply: status=%q partial=%v code=%q", reply.Status, reply.Partial, reply.Code)
	}
	if reply.Act == nil || reply.Act.Effect != "unknown" {
		t.Fatalf("act outcome was not preserved: %+v", reply.Act)
	}
}

func TestActExecutionReplyUnknownEffectWithoutFailureIsInterruptedPartial(t *testing.T) {
	reply, err := ActExecutionReply("action-1", "session-1", nativeActReplyResult(
		"unknown", "", "failed", "SDK_COMPLETION_UNAVAILABLE"))
	if err != nil {
		t.Fatalf("ActExecutionReply returned error: %v", err)
	}
	if reply.Status != "interrupted" || !reply.Partial {
		t.Fatalf("unexpected reply: status=%q partial=%v code=%q", reply.Status, reply.Partial, reply.Code)
	}
}

func TestActExecutionReplyUnknownAppendReadbackIsCompletedPartial(t *testing.T) {
	reply, err := ActExecutionReply("action-1", "session-1", nativeActReplyResult(
		"unknown", "", "completed", "TEXT_MUTATION_UNCONFIRMED"))
	if err != nil {
		t.Fatalf("ActExecutionReply returned error: %v", err)
	}
	if reply.Status != "completed" || !reply.Partial {
		t.Fatalf("unexpected reply: status=%q partial=%v code=%q", reply.Status, reply.Partial, reply.Code)
	}
}

func TestActExecutionReplyNotAppliedFailureIsRejectedWithoutPartial(t *testing.T) {
	reply, err := ActExecutionReply("action-1", "session-1", nativeActReplyResult(
		"not_applied", "TARGET_NOT_FOUND", "failed", "TARGET_NOT_FOUND"))
	if err != nil {
		t.Fatalf("ActExecutionReply returned error: %v", err)
	}
	if reply.Status != "rejected" || reply.Partial || reply.Code != "TARGET_NOT_FOUND" {
		t.Fatalf("unexpected reply: status=%q partial=%v code=%q", reply.Status, reply.Partial, reply.Code)
	}
}

func TestActExecutionReplyAppliedFailureIsFailedPartial(t *testing.T) {
	reply, err := ActExecutionReply("action-1", "session-1", nativeActReplyResult(
		"applied", "VERIFY_FAILED", "failed", "SDK_OR_READBACK_FAILED"))
	if err != nil {
		t.Fatalf("ActExecutionReply returned error: %v", err)
	}
	if reply.Status != "failed" || !reply.Partial || reply.Code != "VERIFY_FAILED" {
		t.Fatalf("unexpected reply: status=%q partial=%v code=%q", reply.Status, reply.Partial, reply.Code)
	}
}
