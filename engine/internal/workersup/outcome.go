package workersup

import "errors"

var ErrWorkerTimedOut = errors.New("WORKER_TIMED_OUT")

// Exit status and a JSON object are not an attempt result. Bind the terminal
// envelope to the frozen registration and require an explicit completed state.
func validateAttemptOutcome(result map[string]any, expected ManifestTest) error {
	if result["testId"] != expected.TestID || result["hash"] != expected.Hash {
		return errors.New("DEFINITION_MISMATCH")
	}
	status, ok := result["status"].(string)
	fenced, hasFence := result["fenced"].(bool)
	message, hasMessage := result["error"].(string)
	if !ok || status != "completed" || !hasFence || fenced || !hasMessage || message != "" {
		return errors.New("WORKER_INVALID_ATTEMPT_OUTCOME")
	}
	return nil
}
