package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
)

var errRunResponseInvalid = errors.New("RUN_RESPONSE_INVALID")

// Waiting observes an Engine-owned run. A caller timeout or interruption stops
// observation and retains its locator; it does not claim the run was cancelled.
func waitForRun(ctx context.Context, c reportCaller, workspace string, result json.RawMessage) (json.RawMessage, error) {
	var run contracts.Run
	if json.Unmarshal(result, &run) != nil || run.RunID == "" {
		return result, errRunResponseInvalid
	}
	for run.SealedAt == "" {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		next, err := c.Call(ctx, "run.status", workspace, map[string]any{"runId": run.RunID})
		if err != nil {
			return result, err
		}
		var status contracts.Run
		if json.Unmarshal(next, &status) != nil || status.RunID != run.RunID {
			return result, errRunResponseInvalid
		}
		result, run = next, status
		if run.SealedAt != "" {
			break
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
	return result, nil
}

func writeRunWaitError(output io.Writer, result json.RawMessage, err error) {
	var run contracts.Run
	_ = json.Unmarshal(result, &run)
	var details any = map[string]string{"message": err.Error()}
	if call := structuredCallError(err); call != nil {
		details = call
	}
	response := map[string]any{"runId": run.RunID, "error": details}
	if run.RunID != "" {
		response["lastObservedRun"] = result
	}
	_ = json.NewEncoder(output).Encode(response)
}

// Engine verdicts retain their richer states in JSON. The human CLI maps those
// states to product exit categories using typed author diagnostics, never text.
func runVerdictExit(ctx context.Context, c reportCaller, workspace string, run contracts.Run) (int, error) {
	if run.Verdict.ExitCode == 0 {
		return 0, nil
	}
	for _, flag := range run.Verdict.Flags {
		if flag == "cancelled" {
			return 130, nil
		}
	}
	raw, err := c.Call(ctx, "run.details", workspace, map[string]any{"runId": run.RunID})
	if err != nil {
		return 0, err
	}
	var details struct {
		Run      contracts.Run       `json:"run"`
		Attempts []contracts.Attempt `json:"attempts"`
	}
	if json.Unmarshal(raw, &details) != nil || details.Run.RunID != run.RunID {
		return 0, errRunResponseInvalid
	}
	for _, attempt := range details.Attempts {
		for _, failure := range attempt.AuthorFailures {
			code := failure.Code
			if errs.IsCode(failure.CauseCode) {
				code = failure.CauseCode
			}
			if cliExitCodes[code] == 64 {
				return 64, nil
			}
		}
	}
	if run.Verdict.Headline == "fail" || run.Verdict.Headline == "flaky" {
		return 1, nil
	}
	return 69, nil
}
