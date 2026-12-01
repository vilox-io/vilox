package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"errors"
)

func interruptedAttempt(attempt contracts.Attempt) bool {
	for _, input := range attempt.Inputs {
		if input.Settlement == "interrupted" || input.Settlement == "running" || input.ErrorCode == "NATIVE_SESSION_CHANGED" {
			return true
		}
	}
	for _, failure := range attempt.AuthorFailures {
		if failure.Code == "OBSERVATION_CONNECTION_INTERRUPTED" || failure.Code == "NATIVE_EXECUTION_INTERRUPTED" || failure.Code == "NATIVE_TRANSPORT_FAILED" {
			return true
		}
	}
	return false
}

func assertionFailure(attempt contracts.Attempt) bool {
	for _, check := range attempt.Checks {
		if check.Required && check.Status == "fail" && !check.AfterUnknownInput {
			return true
		}
	}
	return false
}

// runCase reports whether the device queue may advance, independently of the
// sealed case verdict. Each iteration launches a complete author process with
// fresh fixtures, hooks, node handles and Mock state. Recovery never resumes an
// instruction offset.
func (o *Orchestrator) runCase(ctx context.Context, run contracts.Run, definition workersup.Definition, test workersup.ManifestTest, device contracts.Device, hold contracts.Hold, network attemptNetwork, assignment contracts.RunCellAssignment) bool {
	assertionRetries := 0
	qualificationPasses := 0
	previous, reason := "", ""
	for index := 0; ctx.Err() == nil; index++ {
		current, err := o.Authority.Device(ctx, device.DeviceID)
		if err != nil || current.HoldID != hold.HoldID {
			return false
		}
		currentHold, err := o.Authority.Hold(ctx, hold.HoldID, run.WorkspaceID)
		if err != nil || currentHold.State != "active" {
			return false
		}
		attempt, attemptErr := o.runAttempt(ctx, run, definition, test, current, currentHold, network, index, previous, reason, assignment)
		if attemptErr != nil {
			var admission *authority.Error
			// This candidate never registered, dispatched or wrote an Attempt. Its
			// assignment changed concurrently; take fresh work without inventing a fail.
			return index == 0 && errors.As(attemptErr, &admission) && admission.Code == "RUN_ASSIGNMENT_CHANGED" && admission.NotAdmitted && admission.Settlement == "not_sent"
		}
		if ctx.Err() != nil || attempt.SealedAt == "" {
			return false
		}
		if contains(attempt.Verdict.Flags, "producer_facts_unavailable") {
			return false
		}
		if run.Kind == "qualification" {
			if interruptedAttempt(attempt) {
				return false
			}
			// A settled failure ends this case's qualification without retrying it;
			// its sealed result does not prevent independent cases from running.
			if attempt.Lifecycle != "passed" || attempt.Verdict.Headline != "pass" {
				return true
			}
			qualificationPasses++
			if qualificationPasses < 2 {
				continue
			}
			return true
		}
		if interruptedAttempt(attempt) {
			budget, err := frozenAttemptNetworkLifecycleBudget(definition)
			if err != nil {
				return false
			}
			recoverCtx, cancel := context.WithTimeout(ctx, budget)
			leave, err := o.enterDeviceFinalization(recoverCtx, run.WorkspaceID, run.RunID, device.DeviceID)
			if err == nil {
				_, err = o.resetOwnedRunDevice(recoverCtx, run, hold)
				leave()
			}
			cancel()
			if err != nil {
				return false
			}
			return true
		}
		if assertionFailure(attempt) && assertionRetries < test.Options.Retry && retryEligible(attempt) {
			// Retrying assertions also requires a declared clean starting point.
			if test.Options.Reset[device.Platform] == "" && test.Options.Recovery.Baseline != "beforeEach" {
				return true
			}
			assertionRetries++
			previous, reason = attempt.AttemptID, "assertion"
			continue
		}
		// The sealed verdict describes this case, not whether the device queue
		// may advance. Author errors and timeouts retain their failed result;
		// Interrupted inputs are handled above.
		return true
	}
	return false
}
