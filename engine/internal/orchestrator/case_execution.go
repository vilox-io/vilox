package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"time"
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
	return attempt.Lifecycle == "interrupted"
}

// Each iteration launches a complete author process with fresh fixtures, hooks,
// node handles and Mock state. Recovery never resumes an instruction offset.
func (o *Orchestrator) runCase(ctx context.Context, run contracts.Run, definition workersup.Definition, test workersup.ManifestTest, device contracts.Device, hold contracts.Hold, network attemptNetwork) bool {
	assertionRetries, recoveries := 0, 0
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
		attempt := o.runAttempt(ctx, run, definition, test, current, currentHold, network, index, previous, reason)
		if ctx.Err() != nil || attempt.SealedAt == "" {
			return false
		}
		// RequiredForVerdict preserves business/fixture cleanup failures in the
		// result. Only an unclosed critical producer prevents another case.
		for _, resource := range attempt.Cleanup {
			if resource.Critical && resource.Status != "closed" && (resource.Status != "superseded" || resource.ProofRef == "") {
				return false
			}
		}
		if run.Kind == "qualification" {
			if attempt.Lifecycle != "completed" || attempt.Verdict.Headline != "pass" || interruptedAttempt(attempt) {
				return false
			}
			qualificationPasses++
			if qualificationPasses < 2 {
				continue
			}
			return true
		}
		if interruptedAttempt(attempt) {
			policy := test.Options.Recovery
			if recoveries >= policy.Max || policy.Baseline == "" || policy.Baseline == "reset" && test.Options.Reset[device.Platform] == "" {
				return false
			}
			budget := time.Duration(policy.TimeoutMs) * time.Millisecond
			if budget <= 0 || budget > 5*time.Minute {
				return false
			}
			recoverCtx, cancel := context.WithTimeout(ctx, budget)
			leave, err := o.enterDeviceFinalization(recoverCtx, run.WorkspaceID, run.RunID, device.DeviceID)
			if err == nil {
				expected, readErr := o.Authority.Device(recoverCtx, device.DeviceID)
				err = readErr
				if err == nil {
					_, err = o.Authority.ResetExecution(recoverCtx, run.WorkspaceID, expected)
				}
				leave()
			}
			cancel()
			if err != nil {
				return false
			}
			recoveries++
			previous, reason = attempt.AttemptID, "connection"
			continue
		}
		if attempt.Verdict.Headline == "fail" && assertionRetries < test.Options.Retry && retryEligible(attempt) {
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
		// interrupted inputs and unresolved producers are handled above.
		return true
	}
	return false
}
