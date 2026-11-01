package workersup

import (
	"bytes"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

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
	if ok && status == "error" && hasFence && hasMessage && message != "" {
		raw, present := result["failures"]
		if !present {
			return errors.New("WORKER_INVALID_ATTEMPT_OUTCOME")
		}
		data, err := json.Marshal(raw)
		var failures []contracts.AuthorFailure
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err != nil || decoder.Decode(&failures) != nil || len(failures) == 0 || len(failures) > 1024 || failures[0].Code != message {
			return errors.New("WORKER_INVALID_ATTEMPT_OUTCOME")
		}
		for _, failure := range failures {
			if contracts.Validate("AuthorFailure", failure) != nil {
				return errors.New("WORKER_INVALID_ATTEMPT_OUTCOME")
			}
		}
		first := failures[0]
		return &AuthorError{Phase: "attempt", Code: first.Code, Message: first.Message, Stack: first.Stack, CauseCode: first.CauseCode, DiagnosticsTruncated: first.DiagnosticsTruncated, Failures: failures}
	}
	if !ok || status != "completed" || !hasFence || fenced || !hasMessage || message != "" {
		return errors.New("WORKER_INVALID_ATTEMPT_OUTCOME")
	}
	return nil
}
