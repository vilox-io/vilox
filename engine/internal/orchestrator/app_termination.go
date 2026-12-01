package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const appTerminationTimeout = 30 * time.Second

// An attempt manages the frozen App once it has admitted an App-scoped input or
// owns a capture binding. A terminate input by itself belongs to source-client
// handover and does not prove that this attempt launched or used the App.
func attemptManagedApp(attempt contracts.Attempt, inputs []contracts.NativeInput, app string) bool {
	if app == "" {
		return false
	}
	if attempt.BindingID != "" {
		return true
	}
	for _, input := range inputs {
		if input.AttemptID != attempt.AttemptID || input.DeviceID != attempt.DeviceID || input.Operation == "terminate" ||
			input.Settlement == "not_sent" || input.Settlement == "rejected_before_effect" {
			continue
		}
		payload, _ := input.Payload.(map[string]any)
		if payload["app"] == app {
			return true
		}
	}
	return false
}

// Termination is one bounded native terminate for the attempt's frozen App. An
// uncertain result fails the attempt with the original platform error and is
// never reconciled or retried.
func (o *Orchestrator) terminateAttemptApp(ctx context.Context, workspace string, attempt *contracts.Attempt, app string, inputs []contracts.NativeInput) contracts.NativeInput {
	if !attemptManagedApp(*attempt, inputs, app) {
		return contracts.NativeInput{}
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), appTerminationTimeout)
	defer cancel()
	input, err := o.Authority.Input(stop, workspace, attempt.HoldID, attempt.AttemptID, attempt.AttemptID+":app_terminate", "terminate", map[string]any{"app": app}, "")
	if err != nil {
		err = &providers.CodedCause{Code: "APP_TERMINATE_FAILED", Cause: err}
	} else if input.InputID == "" {
		err = &providers.CodedCause{Code: "APP_TERMINATE_FAILED", Cause: errors.New("APP_TERMINATE_NOT_RECORDED")}
	} else if input.Settlement != "settled_ok" {
		code := input.ErrorCode
		if code == "" {
			code = input.Settlement
		}
		err = &providers.CodedCause{Code: "APP_TERMINATE_FAILED", Cause: errors.New(code)}
	}
	if err == nil {
		return input
	}
	attempt.Lifecycle = "failed"
	if o.Evidence == nil {
		attempt.EvidenceComplete = false
		return input
	}
	evidenceCtx, evidenceCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer evidenceCancel()
	if evidenceErr := o.recordPreparationFailure(evidenceCtx, workspace, *attempt, "app.terminate", err); evidenceErr != nil {
		attempt.EvidenceComplete = false
		slog.Error("App termination diagnostic unavailable", "attemptId", attempt.AttemptID, "deviceId", attempt.DeviceID, "cause", err, "evidenceError", evidenceErr)
	}
	return input
}
