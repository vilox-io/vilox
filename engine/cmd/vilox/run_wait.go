package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/errs"
)

var errRunResponseInvalid = errors.New("RUN_RESPONSE_INVALID")

func runStatus(value map[string]any) string {
	if status, _ := value["status"].(string); status != "" {
		return status
	}
	return ""
}

func runFinished(raw json.RawMessage) bool {
	var payload struct {
		Run    map[string]any `json:"run"`
		Result map[string]any `json:"result"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	status := runStatus(payload.Run)
	if status == "" {
		status = runStatus(payload.Result)
	}
	switch status {
	case "passed", "failed", "skipped", "cancelled":
		return true
	}
	return false
}

func waitForRun(ctx context.Context, c *client.Client, workspace string, result json.RawMessage) (json.RawMessage, error) {
	var started struct {
		RunID string `json:"runId"`
	}
	if json.Unmarshal(result, &started) != nil || started.RunID == "" {
		return result, errRunResponseInvalid
	}
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		next, err := c.Call(ctx, "run.get", workspace, map[string]any{"runId": started.RunID})
		if err != nil {
			return result, err
		}
		result = next
		if runFinished(result) {
			return result, nil
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
}

func writeRunWaitError(output io.Writer, result json.RawMessage, err error) {
	var started struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(result, &started)
	code := errs.CodeOf(err)
	if code == "" {
		code = "OPERATION_FAILED"
	}
	response := map[string]any{"error": map[string]string{"code": code, "message": err.Error()}}
	if started.RunID != "" {
		response["runId"] = started.RunID
		response["lastObservedRun"] = result
	}
	_ = json.NewEncoder(output).Encode(response)
}
